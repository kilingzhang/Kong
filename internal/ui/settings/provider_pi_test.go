package settings

import (
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestPiAccountPageRendersSafeStatus(t *testing.T) {
	host := newFakeHost()
	s := New(host)
	s.PiProviders = map[string]*PiProviderUIState{
		kit.LocalServerID: {
			Loaded: true,
			Status: agentproto.PiStatus{
				Installed:       true,
				Version:         "1.8.0",
				BinaryPath:      "/Users/test/.n/bin/pi",
				AuthStatus:      agentproto.ExternalCLIAuthAuthenticated,
				ConfigDir:       "/Users/test/.pi/agent",
				AuthPath:        "/Users/test/.pi/agent/auth.json",
				SettingsPath:    "/Users/test/.pi/agent/settings.json",
				ModelsPath:      "/Users/test/.pi/agent/models.json",
				DefaultProvider: "magpie",
				DefaultModel:    "zcode/GLM-5.3-Flash",
				DefaultThinking: "max",
				AuthProviders: []agentproto.PiAuthProvider{
					{Provider: "google-ai-ultra", Type: "oauth"},
				},
				ModelProviders: []agentproto.PiModelProvider{
					{Name: "magpie", API: "openai-completions", BaseURL: "http://127.0.0.1:3425/v1", ModelCount: 2, HasAPIKey: true},
				},
				Models: []agentproto.ModelOption{
					{ID: "zcode/GLM-5.3-Flash", Model: "zcode/GLM-5.3-Flash", DisplayName: "GLM 5.3 Flash"},
					{ID: "deepseek/deepseek-v4.1", Model: "deepseek/deepseek-v4.1", DisplayName: "DeepSeek V4.1"},
				},
			},
		},
	}

	s.Navigate(CategoryIndex("agents"))
	s.NavigateSubpage("agent_pi")
	tx := host.Msg()
	if got := s.subpageTitle(tx, "agent_pi"); got != tx.PiBinTitle() {
		t.Fatalf("Pi subpage title = %q, want %q", got, tx.PiBinTitle())
	}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		c.Root().Background(content)
		ui.Scroll(c).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(18, 24).Children(func() {
				s.RenderBody(c, p, card)
			})
		})
	}, 920, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeTesterPNG(t, dir, "pi-account-light.png", tt)
		tt.SetDark(true)
		tt.Frame()
		writeTesterPNG(t, dir, "pi-account-dark.png", tt)
		tt.SetDark(false)
		tt.Frame()
	}

	for _, want := range []string{
		tx.PiAccountHeading(),
		tx.PiAccountStatusSignedInFmt("google-ai-ultra"),
		tx.PiAccountModelsCountFmt(2),
		tx.PiAccountDefaultModelTitle(),
		"magpie · zcode/GLM-5.3-Flash · " + tx.PiAccountThinkingFmt("max"),
		tx.PiConfigHeading(),
		tx.PiConfigDirTitle(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in Pi page, texts=%v", want, tt.Texts())
		}
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "SECRET") {
			t.Fatalf("Pi page leaked a credential: %v", tt.Texts())
		}
	}
}

func TestPiIsHiddenOptionalCLIByDefault(t *testing.T) {
	host := newFakeHost()
	s := New(host)
	s.Navigate(CategoryIndex("agents"))
	tx := host.Msg()
	tt := settingsBodyTester(host, s)
	tt.Frame()
	if !tt.HasText(tx.CliRuntimesMoreShowFmt(5)) {
		t.Fatalf("Pi should be counted among hidden optional CLIs, texts=%v", tt.Texts())
	}
	if tt.HasText(tx.PiBinInstallAction()) {
		t.Fatalf("Pi should stay hidden until the optional CLI list is expanded, texts=%v", tt.Texts())
	}

	s.CLIRuntimes.MoreExpanded = true
	tt.Frame()
	if !tt.HasText(tx.PiBinInstallAction()) {
		t.Fatalf("Pi should appear after expanding optional CLIs, texts=%v", tt.Texts())
	}
}

func TestPiInstalledCLIShowsManage(t *testing.T) {
	host := newFakeHost()
	s := New(host)
	s.PiProviders = map[string]*PiProviderUIState{
		kit.LocalServerID: {
			Loaded: true,
			Status: agentproto.PiStatus{
				Installed:     true,
				Version:       "1.8.0",
				AuthStatus:    agentproto.ExternalCLIAuthAuthenticated,
				AuthProviders: []agentproto.PiAuthProvider{{Provider: "google-ai-ultra", Type: "oauth"}},
			},
		},
	}
	s.Navigate(CategoryIndex("agents"))
	tx := host.Msg()
	tt := settingsBodyTester(host, s)
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeTesterPNG(t, dir, "pi-hidden-installed-light.png", tt)
	}
	if !tt.HasText(tx.CliRuntimesMoreShowFmt(5)) {
		t.Fatalf("installed Pi should still be hidden by default, texts=%v", tt.Texts())
	}
	if tt.HasText(tx.AgentsManageAction()) {
		t.Fatalf("Pi management must stay hidden until optional CLIs expand, texts=%v", tt.Texts())
	}

	s.CLIRuntimes.MoreExpanded = true
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeTesterPNG(t, dir, "pi-optional-light.png", tt)
		tt.SetDark(true)
		tt.Frame()
		writeTesterPNG(t, dir, "pi-optional-dark.png", tt)
		tt.SetDark(false)
		tt.Frame()
	}
	if !tt.HasText(tx.PiBinTitle()) {
		t.Fatalf("installed Pi should show after expanding optional CLIs, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.CodexBinStatusReadyFmt("1.8.0")) {
		t.Fatalf("Pi summary should show the loaded installed version, texts=%v", tt.Texts())
	}
	if !tt.HasText("google-ai-ultra") {
		t.Fatalf("Pi summary should show the signed-in account, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.AgentsManageAction()) {
		t.Fatalf("Pi summary should expose management, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.CliRuntimesMoreHide()) {
		t.Fatalf("expanded optional CLI list should offer collapse, texts=%v", tt.Texts())
	}
}

func TestPiUninstalledCLINeverShowsManage(t *testing.T) {
	cases := []struct {
		name   string
		status agentproto.PiStatus
	}{
		{
			name:   "without config",
			status: agentproto.PiStatus{Installed: false},
		},
		{
			name: "with existing auth config",
			status: agentproto.PiStatus{
				Installed:     false,
				AuthProviders: []agentproto.PiAuthProvider{{Provider: "google-ai-ultra", Type: "oauth"}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := newFakeHost()
			s := New(host)
			s.PiProviders = map[string]*PiProviderUIState{
				kit.LocalServerID: {Loaded: true, Status: tc.status},
			}
			s.CLIRuntimes.MoreExpanded = true
			s.Navigate(CategoryIndex("agents"))
			tx := host.Msg()
			tt := settingsBodyTester(host, s)
			tt.Frame()
			if tt.HasText(tx.AgentsManageAction()) {
				t.Fatalf("uninstalled Pi must not expose management, texts=%v", tt.Texts())
			}
			if !tt.HasText(tx.PiBinInstallAction()) {
				t.Fatalf("Pi install action should remain available, texts=%v", tt.Texts())
			}
		})
	}
}

func settingsBodyTester(host *fakeHost, s *Controller) *ui.Tester {
	return ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		c.Root().Background(content)
		ui.Scroll(c).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(18, 24).Children(func() {
				s.RenderBody(c, p, card)
			})
		})
	}, 920, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
}
