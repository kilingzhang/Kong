package settings

import (
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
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
	tx := host.Tx()
	if got := s.pageTitle(tx, s.currentPage()); got != tx.PiBinTitle() {
		t.Fatalf("Pi subpage title = %q, want %q", got, tx.PiBinTitle())
	}
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		c.Root().Style(style.Background(content))
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(18, 24)).Children(func() {
				s.showPage(p, card)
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

func settingsBodyTester(host *fakeHost, s *Controller) *ui.Tester {
	return ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		c.Root().Style(style.Background(content))
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(18, 24)).Children(func() {
				s.showPage(p, card)
			})
		})
	}, 920, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
}
