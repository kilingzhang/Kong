package settings

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func clickControlByRole(t *testing.T, tt *ui.Tester, role ui.AccessRole, name string) {
	t.Helper()
	ctrl, ok := tt.AccessByRole(role, name)
	if !ok || ctrl.Bounds.W <= 0 || ctrl.Bounds.H <= 0 {
		t.Fatalf("missing visible control (%v, %q): texts=%v", role, name, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: ctrl.Bounds.X + ctrl.Bounds.W/2, Y: ctrl.Bounds.Y + ctrl.Bounds.H/2})
	tt.Frame()
}

func writeTesterPNG(t *testing.T, dir, filename string, tt *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, filename))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsSettingsAIProvidersCRUDAndProbes(t *testing.T) {
	host := newFakeHost()
	tx := locales.In("en")
	var gotModelsIn kongrpc.AIProviderModelsInput
	var gotTestIn kongrpc.AIProviderTestInput
	host.callNodeFn = func(_ context.Context, _ string, method string, params, out any) error {
		switch method {
		case "ai.provider.models":
			gotModelsIn = params.(kongrpc.AIProviderModelsInput)
			*out.(*kongrpc.AIProviderModelsOutput) = kongrpc.AIProviderModelsOutput{
				Models:            []string{"magpie-qwen", "deepseek-v3"},
				AutoResolvedModel: "magpie-qwen",
				BaseURL:           gotModelsIn.BaseURL,
			}
		case "ai.provider.test":
			gotTestIn = params.(kongrpc.AIProviderTestInput)
			*out.(*kongrpc.AIProviderTestOutput) = kongrpc.AIProviderTestOutput{
				OK:        true,
				Models:    []string{"magpie-qwen"},
				Model:     "magpie-qwen",
				BaseURL:   gotTestIn.BaseURL,
				LatencyMs: 24,
			}
		}
		return nil
	}

	s := New(host)
	s.Navigate(CategoryIndex("agents"))
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		c.Root().Style(style.Background(content))
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(18, 22)).Children(func() {
				s.showPage(p, card)
			})
		})
	}, 920, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	if !tt.HasText(tx.AgentsModelServicesHeading()) || !tt.HasText(tx.AiProvidersTitle()) || !tt.HasText(tx.SystemOneTitle()) {
		t.Fatalf("expected Model Services rows on Agents overview: %v", tt.Texts())
	}

	// Open AI Providers subpage (initially empty).
	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersTitle())
	if s.Nav.Subpage != "agent_ai_providers" || !tt.HasText(tx.AiProvidersEmptyHint()) {
		t.Fatalf("expected agent_ai_providers empty hint, subpage=%q texts=%v", s.Nav.Subpage, tt.Texts())
	}

	// Add first provider.
	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersAddAction())
	s.AIProviders.Draft.Name = "Local Magpie"
	s.AIProviders.Draft.BaseURL = "http://127.0.0.1:3425/v1"
	s.AIProviders.Draft.APIKey = "sk-local-1"
	tt.Frame()

	// Fetch models & test connection against mocked RPCs.
	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersRefreshModelsAction())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(s.AIProviders.Probe.Models) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
	if gotModelsIn.BaseURL != "http://127.0.0.1:3425/v1" || len(s.AIProviders.Probe.Models) != 2 {
		t.Fatalf("unexpected model fetch: in=%+v models=%v", gotModelsIn, s.AIProviders.Probe.Models)
	}

	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersTestAction())
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !s.AIProviders.Probe.TestOK {
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
	if !s.AIProviders.Probe.TestOK || gotTestIn.APIKey != "sk-local-1" {
		t.Fatalf("expected test connection OK, probe=%+v in=%+v", s.AIProviders.Probe, gotTestIn)
	}

	// Save persists provider, strips plaintext API key, marks HasAPIKey, and auto-sets default.
	s.AIProviders.Draft.DefaultModel = "custom-unlisted-model"
	// The background model names a faster model for titles and suggestions.
	s.AIProviders.Draft.BackgroundModel = "  deepseek-v3  "
	tt.Frame()
	if !tt.HasText(tx.AiProvidersBackgroundModelLabel()) || !tt.HasText(tx.AiProvidersBackgroundModelDesc()) {
		t.Fatalf("expected the background model row in the provider editor: %v", tt.Texts())
	}
	tt.Frame()
	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersSaveAction())
	nc := host.nodeConfigs[kit.LocalServerID]
	if len(nc.AI.Providers) != 1 || nc.AI.DefaultProviderID != nc.AI.Providers[0].ID ||
		!nc.AI.Providers[0].HasAPIKey || nc.AI.Providers[0].APIKey != "" ||
		nc.AI.Providers[0].DefaultModel != "custom-unlisted-model" ||
		nc.AI.Providers[0].BackgroundModel != "deepseek-v3" {
		t.Fatalf("unexpected saved NodeConfig AI state: %+v", nc.AI)
	}

	// Reopening the editor reloads the saved background model.
	s.startEditAIProvider(kit.LocalServerID, nc.AI.Providers[0])
	tt.Frame()
	if got := s.AIProviders.Draft.BackgroundModel; got != "deepseek-v3" {
		t.Fatalf("reopened draft background model = %q, want %q", got, "deepseek-v3")
	}

	// Add second enabled provider and promote it to Default.
	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersAddAction())
	s.AIProviders.Draft.Name = "OpenAI Cloud"
	s.AIProviders.Draft.BaseURL = "https://api.openai.com/v1"
	s.AIProviders.Draft.DefaultModel = "gpt-4o-mini"
	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersSaveAction())
	nc = host.nodeConfigs[kit.LocalServerID]
	if len(nc.AI.Providers) != 2 {
		t.Fatalf("expected 2 saved providers, got %+v", nc.AI.Providers)
	}
	secondID := nc.AI.Providers[1].ID
	s.setDefaultAIProvider(kit.LocalServerID, secondID)
	tt.Frame()
	if got := host.nodeConfigs[kit.LocalServerID].AI.DefaultProviderID; got != secondID {
		t.Fatalf("DefaultProviderID = %q, want %q", got, secondID)
	}

	// Delete second provider cleanly.
	s.deleteAIProvider(kit.LocalServerID, secondID)
	tt.Frame()
	if len(host.nodeConfigs[kit.LocalServerID].AI.Providers) != 1 {
		t.Fatalf("expected 1 provider after delete, got %+v", host.nodeConfigs[kit.LocalServerID].AI.Providers)
	}

	// Clearing the background model returns background work to the default model.
	s.startEditAIProvider(kit.LocalServerID, host.nodeConfigs[kit.LocalServerID].AI.Providers[0])
	s.AIProviders.Draft.BackgroundModel = ""
	tt.Frame()
	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersSaveAction())
	if got := host.nodeConfigs[kit.LocalServerID].AI.Providers[0].BackgroundModel; got != "" {
		t.Fatalf("cleared background model = %q, want empty", got)
	}
}

func TestSystemOneSettingsPageAndProbes(t *testing.T) {
	host := newFakeHost()
	tx := locales.In("en")
	var gotSysTest kongrpc.SystemOneTestInput
	host.callNodeFn = func(_ context.Context, _ string, method string, params, out any) error {
		if method == "ai.systemone.test" {
			gotSysTest = params.(kongrpc.SystemOneTestInput)
			*out.(*kongrpc.SystemOneTestOutput) = kongrpc.SystemOneTestOutput{
				OK:        true,
				Endpoint:  gotSysTest.Endpoint,
				Model:     gotSysTest.Model,
				LatencyMs: 31,
			}
		}
		return nil
	}

	s := New(host)
	s.Navigate(CategoryIndex("agents"))
	s.NavigateSubpage("agent_systemone")
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		c.Root().Style(style.Background(content))
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(18, 22)).Children(func() {
				s.showPage(p, card)
			})
		})
	}, 920, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	if !tt.HasText(tx.SystemOneEnabledLabel()) || !tt.HasText(tx.SystemOneFootnote()) {
		t.Fatalf("missing SystemOne controls or footnote: %v", tt.Texts())
	}

	// Toggle Enabled switch and configure custom endpoint/timeout/token.
	clickControlByRole(t, tt, ui.RoleSwitch, tx.SystemOneEnabledLabel())
	if !host.nodeConfigs[kit.LocalServerID].AI.SystemOne.Enabled {
		t.Fatal("expected SystemOne Enabled persisted")
	}

	s.AIProviders.SystemOne.Endpoint = "http://127.0.0.1:4400/v1/systemone"
	s.AIProviders.SystemOne.Model = "typesafe/jev-fast"
	s.AIProviders.SystemOne.Timeout = "2400"
	s.AIProviders.SystemOne.Token = "sys-tok-99"
	tt.Frame()
	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersSaveAction())

	saved := host.nodeConfigs[kit.LocalServerID].AI.SystemOne
	if saved.Endpoint != "http://127.0.0.1:4400/v1/systemone" || saved.Model != "typesafe/jev-fast" ||
		saved.TimeoutMs != 2400 || !saved.HasToken || saved.Token != "" {
		t.Fatalf("unexpected saved SystemOne config: %+v", saved)
	}

	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersTestAction())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !s.AIProviders.SystemOne.TestHasRun {
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
	if !s.AIProviders.SystemOne.TestOK || gotSysTest.Endpoint != "http://127.0.0.1:4400/v1/systemone" {
		t.Fatalf("expected SystemOne test OK, state=%+v input=%+v", s.AIProviders.SystemOne, gotSysTest)
	}

	clickControlByRole(t, tt, ui.RoleButton, tx.AiProvidersAPIKeyClear())
	if host.nodeConfigs[kit.LocalServerID].AI.SystemOne.HasToken {
		t.Fatal("expected SystemOne token cleared")
	}
}

func TestAIProvidersAndSystemOneVisualSnapshots(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}

	makeHost := func() *fakeHost {
		h := newFakeHost()
		nc := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
		nc.AI = kongproto.NodeAIConfig{
			DefaultProviderID: "magpie",
			Providers: []kongproto.AIProviderConfig{
				{
					ID:              "magpie",
					Name:            "Local Magpie",
					Protocol:        kongproto.AIProtocolOpenAICompatible,
					Enabled:         true,
					BaseURL:         "http://127.0.0.1:3425/v1",
					DefaultModel:    "gpt-4o-mini",
					AllowMeshBorrow: true,
					HasAPIKey:       true,
				},
				{
					ID:       "backup",
					Name:     "Staging Gateway",
					Protocol: kongproto.AIProtocolOpenAICompatible,
					Enabled:  false,
					BaseURL:  "https://staging.example/v1",
				},
			},
			SystemOne: kongproto.SystemOneConfig{
				Enabled:   true,
				Endpoint:  kongproto.DefaultSystemOneURL,
				Model:     kongproto.DefaultSystemOneModel,
				TimeoutMs: kongproto.DefaultSystemOneTimeoutMs,
				HasToken:  true,
			},
		}
		h.nodeConfigs = map[string]kongproto.NodeConfig{kit.LocalServerID: nc}
		return h
	}

	renderSnap := func(dark bool, width float32, setup func(*Controller, *fakeHost), filename string) {
		h := makeHost()
		s := New(h)
		setup(s, h)
		tt := ui.NewTesterWith(func() {
			c := ui.Current()
			_, p, _ := h.WindowTheme()
			_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
			c.Root().Style(style.Background(content))
			ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(18, 24)).Children(func() {
					s.showPage(p, card)
				})
			})
		}, width, 680, ui.TesterOptions{
			Preferences: ui.Preferences{ReduceMotion: true},
		})
		tt.SetDark(dark)
		tt.Frame()
		writeTesterPNG(t, dir, filename, tt)
	}

	renderSnap(false, 920, func(s *Controller, _ *fakeHost) {
		s.Navigate(CategoryIndex("agents"))
	}, "agents-overview.png")
	renderSnap(false, 920, func(s *Controller, h *fakeHost) {
		s.Navigate(CategoryIndex("agents"))
		s.NavigateSubpage("agent_ai_providers")
		s.startEditAIProvider(kit.LocalServerID, h.nodeConfigs[kit.LocalServerID].AI.Providers[0])
	}, "ai-providers-light.png")
	renderSnap(true, 920, func(s *Controller, h *fakeHost) {
		s.Navigate(CategoryIndex("agents"))
		s.NavigateSubpage("agent_ai_providers")
		s.startEditAIProvider(kit.LocalServerID, h.nodeConfigs[kit.LocalServerID].AI.Providers[0])
	}, "ai-providers-dark.png")
	// A chosen background model with the fetched model list adds its picker.
	openWithModels := func(s *Controller, h *fakeHost) {
		s.Navigate(CategoryIndex("agents"))
		s.NavigateSubpage("agent_ai_providers")
		s.startEditAIProvider(kit.LocalServerID, h.nodeConfigs[kit.LocalServerID].AI.Providers[0])
		s.AIProviders.Probe.Models = []string{"gpt-4o-mini", "auto/deepseek-v4.1-flash", "zcode/GLM-5.4"}
	}
	renderSnap(false, 920, func(s *Controller, h *fakeHost) {
		openWithModels(s, h)
		s.AIProviders.Draft.BackgroundModel = "auto/deepseek-v4.1-flash"
	}, "ai-providers-background-model.png")
	renderSnap(false, 640, func(s *Controller, h *fakeHost) {
		openWithModels(s, h)
		s.AIProviders.Draft.BackgroundModel = "auto/deepseek-v4.1-flash"
	}, "ai-providers-narrow.png")
	renderSnap(false, 920, func(s *Controller, _ *fakeHost) {
		s.Navigate(CategoryIndex("agents"))
		s.NavigateSubpage("agent_systemone")
	}, "ai-systemone-light.png")
}
