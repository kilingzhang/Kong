package translation

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func normalizeServerID(id string) string {
	s := strings.TrimSpace(id)
	if s == "" || s == localServerID {
		return localServerID
	}
	return s
}

type fakeTranslationHost struct {
	prefs      prefs.TranslationPluginPreferences
	nodeCfg    map[string]kongproto.NodeConfig
	prefSaves  int
	invals     int
	submitted  []string
	submittedN int
	callNodeFn func(ctx context.Context, nodeID, method string, params, out any) error
}

func newFakeTranslationHost() *fakeTranslationHost {
	return &fakeTranslationHost{
		prefs: prefs.TranslationPluginPreferences{
			Enabled:        true,
			DefaultEnabled: true,
			ReadingMode:    prefs.TranslationModeBilingual,
		},
		nodeCfg: make(map[string]kongproto.NodeConfig),
	}
}

func (h *fakeTranslationHost) TranslationPrefs(serverID string) prefs.TranslationPluginPreferences {
	if nc, ok := h.nodeCfg[normalizeServerID(serverID)]; ok {
		return prefs.TranslationPluginPreferencesFromNode(nc.Translation)
	}
	return h.prefs
}
func (h *fakeTranslationHost) NodeConfigFor(target string) (kongproto.NodeConfig, bool) {
	nc, ok := h.nodeCfg[normalizeServerID(target)]
	return nc, ok
}
func (h *fakeTranslationHost) StoreNodeConfig(target string, nc kongproto.NodeConfig) {
	h.nodeCfg[normalizeServerID(target)] = nc
}
func (h *fakeTranslationHost) PushNodeConfigAsync(string, kongproto.NodeConfig, *string, bool, func(kongproto.NodeConfig, error)) {
}
func (h *fakeTranslationHost) MutateNodeConfigAsync(target string, mutate func(*kongproto.NodeConfig), _ *string, _ bool, onDone func(kongproto.NodeConfig, error)) {
	key := normalizeServerID(target)
	nc, ok := h.nodeCfg[key]
	if !ok {
		nc = kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
		prefs.ApplyTranslationPluginPreferences(&nc.Translation, h.prefs)
	}
	mutate(&nc)
	h.nodeCfg[key] = nc
	if onDone != nil {
		onDone(nc, nil)
	}
}
func (h *fakeTranslationHost) FetchNodeConfigAsync(string, func(kongproto.NodeConfig, error)) {}
func (h *fakeTranslationHost) RuntimeReady() bool                                             { return false }
func (h *fakeTranslationHost) EffectiveSettingsTarget() string                                { return "local" }
func (h *fakeTranslationHost) SettingsTargetLabel(_ locales.Messages, targetID string) string {
	return targetID
}
func (h *fakeTranslationHost) HasControlBackendFor(string) bool { return true }
func (h *fakeTranslationHost) TargetNodeID(id string) string    { return id }
func (h *fakeTranslationHost) CallNode(ctx context.Context, nodeID, method string, params, out any) error {
	if h.callNodeFn != nil {
		return h.callNodeFn(ctx, nodeID, method, params, out)
	}
	return nil
}
func (h *fakeTranslationHost) NavigateSubpage(string)          {}
func (h *fakeTranslationHost) OpenSettingsCategory(string)     {}
func (h *fakeTranslationHost) PostHubUIUpdate(fn func())       { fn() }
func (h *fakeTranslationHost) InvalidateAllWindows()           { h.invals++ }
func (h *fakeTranslationHost) InvalidateSettingsViews()        {}
func (h *fakeTranslationHost) Tx(*ui.Context) locales.Messages { return locales.In("en") }
func (h *fakeTranslationHost) Messages() locales.Messages      { return locales.In("en") }
func (h *fakeTranslationHost) IsDesktopPlatform() bool         { return true }
func (h *fakeTranslationHost) CompactDockedComposer() bool     { return false }
func (h *fakeTranslationHost) UseGlassMaterial() bool          { return false }
func (h *fakeTranslationHost) UseAdaptiveSheetViewport() bool  { return false }
func (h *fakeTranslationHost) MotionDisabled(*ui.Context) bool { return true }
func (h *fakeTranslationHost) ContentFontSize() float32        { return 14 }
func (h *fakeTranslationHost) ProseLineHeight() float32        { return 1.5 }
func (h *fakeTranslationHost) ConfigureAdaptiveDialog(*ui.Context, ui.Element, ui.Element, float32) (bool, float32) {
	return false, 0
}
func (h *fakeTranslationHost) StyleAdaptiveDialogPanel(*ui.Context, ui.Element, bool, ui.Color) {}
func (h *fakeTranslationHost) BindAdaptiveSheetGesture(*ui.Context, ui.Element, ui.Element, string, bool, func(), ui.Color) bool {
	return false
}
func (h *fakeTranslationHost) TouchHapticLight(*ui.Context)                 {}
func (h *fakeTranslationHost) IsSubagentOrSwarmSession(string) bool         { return false }
func (h *fakeTranslationHost) ItemTextForTranslation(string, string) string { return "" }
func (h *fakeTranslationHost) ApplyDirectItemOverlay(string, string, *agentproto.TurnItemOverlay) {
}
func (h *fakeTranslationHost) DeleteDirectItemOverlay(string, string) {}
func (h *fakeTranslationHost) UserOriginalPromptInSession(string, string) string {
	return ""
}
func (h *fakeTranslationHost) ScheduleClientCacheSaveSession(string) {}
func (h *fakeTranslationHost) FormatError(err error) string          { return err.Error() }
func (h *fakeTranslationHost) SubmitOrSteer(blockID, prompt string, _ bool, _ bool) {
	h.submitted = append(h.submitted, blockID+":"+prompt)
	h.submittedN++
}
func (h *fakeTranslationHost) PromptReferenceSpans(string) []TextSpan { return nil }
func (h *fakeTranslationHost) RegisterBilingualCitationElement(*ui.Context, kit.Palette, string, string, ui.Element) {
}
func (h *fakeTranslationHost) NoteStreamReveal(string, ui.Element) {}
func (h *fakeTranslationHost) TurnFooterActionSize(*ui.Context) (float32, float32) {
	return 24, 24
}
func (h *fakeTranslationHost) StyleTurnGhostAction(_ *ui.Context, btn ui.Element, _ kit.Palette, _ bool, _ bool) ui.Element {
	return btn
}
func (h *fakeTranslationHost) IsTextSpeakable(string) bool                 { return false }
func (h *fakeTranslationHost) IsSpeakingText(string) bool                  { return false }
func (h *fakeTranslationHost) ToggleSpeakText(*ui.Context, string, string) {}

func TestTranslationOverridesAndPendingPromptRecovery(t *testing.T) {
	host := newFakeTranslationHost()
	ctrl := NewController(host)

	if !ctrl.EnabledFor("sess-1", agentproto.EngineCodex) {
		t.Fatal("expected enabled by default")
	}
	ctrl.SetAgentOverride("local", agentproto.EngineClaude, false)
	if ctrl.EnabledFor("sess-1", agentproto.EngineClaude) {
		t.Fatal("expected agent override to disable Claude")
	}
	ctrl.SetSessionOverride("sess-1", true)
	if !ctrl.EnabledFor("sess-1", agentproto.EngineClaude) || ctrl.ScopeSource("sess-1", agentproto.EngineClaude) != "session" {
		t.Fatal("expected session override to take precedence over the agent override")
	}
	ctrl.SetSessionOverride("@hostid:node-a/sess-2", false)
	if !ctrl.EnabledFor("sess-1", agentproto.EngineClaude) {
		t.Fatal("expected another device's session override to leave the local device unchanged")
	}
	if ctrl.EnabledFor("@hostid:node-a/sess-2", agentproto.EngineClaude) {
		t.Fatal("expected the remote device's own session override to disable translation there")
	}
	ctrl.ClearSessionOverride("sess-1")
	if ctrl.ScopeSource("sess-1", agentproto.EngineClaude) != "agent" {
		t.Fatalf("expected agent scope after clear, got %q", ctrl.ScopeSource("sess-1", agentproto.EngineClaude))
	}
	if v, ok := lookupSessionOverride(map[string]bool{"@hostid:node-a/sess-9": true}, "sess-9"); !ok || !v {
		t.Fatal("expected legacy qualified session override keys to match their raw ID")
	}

	ctrl.RecordPendingUser("sess-1", "blk-1", "Translate this", &agentproto.TurnItemOverlay{
		Kind:         "user_translation",
		OriginalText: "翻译这段",
	}, "")
	if got := ctrl.UserOriginalPromptForSent("sess-1", "blk-1", "Translate this"); got != "翻译这段" {
		t.Fatalf("unexpected recovered prompt: %q", got)
	}
}

func TestSendErrorsAndSelectionDirection(t *testing.T) {
	if msg, ok := SendErrorMessage(&kongproto.APIError{Code: kongproto.ErrCodeTranslationFailed, Message: "quota"}); !ok || msg != "quota" {
		t.Fatalf("unexpected APIError translation parse: ok=%v msg=%q", ok, msg)
	}
	if !IsSendError(SendError{Err: errors.New("boom")}) {
		t.Fatal("expected SendError recognized")
	}
	if SelectionDirection("请解释这个架构") != "zh_to_en" {
		t.Fatal("expected zh_to_en")
	}
	if SelectionDirection("Explain this architecture") != "en_to_zh" {
		t.Fatal("expected en_to_zh")
	}
}

func TestBilingualMarkdownShowsReadableCitationLabels(t *testing.T) {
	host := newFakeTranslationHost()
	ctrl := NewController(host)
	const quoted = "quoted passage"
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      "thread",
		MessageID:     "message",
		Text:          quoted,
		Start:         0,
		End:           citation.RuneLen(quoted),
	}
	link := citation.Serialize(cit)
	english := "See " + link + " for context."
	chinese := "查看 " + link + " 了解上下文。"
	item := ItemSnapshot{
		ID: "item", Kind: "assistant", Status: "completed", Completed: true,
		Text: english,
		ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			PluginID: {
				PluginID: PluginID, Kind: "assistant_translation", Status: "ready",
				Translated: chinese, ReadingText: chinese,
			},
		},
	}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		t := c.Theme()
		opts := &markdown.Options{Theme: markdown.DefaultTheme(t)}
		ctrl.RenderBilingualMarkdown(c, BilingualOpts{
			T: t, P: p, Secondary: p.Text, Tertiary: p.Text.Alpha(0.6),
			CardBg: p.SurfaceRaised, CardBorder: p.Border,
			KeyPrefix: "bilingual-citation", Item: item, RenderText: english, MdOpts: opts,
		})
	}, 640, 360, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if tt.HasText("Assistant quote") {
		t.Fatalf("bilingual citation kept the wire label: %v", tt.Texts())
	}
	if !tt.HasText(quoted) {
		t.Fatalf("bilingual citation did not show the quoted text: %v", tt.Texts())
	}
}

func TestTranslationSettingsAIProviderBindingAndSnapshots(t *testing.T) {
	host := newFakeTranslationHost()
	var gotModelsIn kongrpc.TranslationModelsInput
	var gotTestIn kongrpc.TranslationTestInput
	host.callNodeFn = func(_ context.Context, _ string, method string, params, out any) error {
		switch method {
		case "plugin.translation.models":
			gotModelsIn = params.(kongrpc.TranslationModelsInput)
			*out.(*kongrpc.TranslationModelsOutput) = kongrpc.TranslationModelsOutput{
				Models:            []string{"magpie-qwen", "gpt-4o-mini"},
				AutoResolvedModel: "magpie-qwen",
			}
		case "plugin.translation.test":
			gotTestIn = params.(kongrpc.TranslationTestInput)
			*out.(*kongrpc.TranslationTestOutput) = kongrpc.TranslationTestOutput{
				OK:     true,
				Models: []string{"magpie-qwen"},
				Model:  "magpie-qwen",
			}
		}
		return nil
	}

	nc := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
	nc.Translation.Plugin.Enabled = true
	nc.Translation.Enabled = true
	nc.AI = kongproto.NodeAIConfig{
		DefaultProviderID: "magpie",
		Providers: []kongproto.AIProviderConfig{{
			ID:              "magpie",
			Name:            "Local Magpie",
			Protocol:        kongproto.AIProtocolOpenAICompatible,
			Enabled:         true,
			BaseURL:         "http://127.0.0.1:3425/v1",
			DefaultModel:    "magpie-qwen",
			AllowMeshBorrow: true,
			HasAPIKey:       true,
		}},
	}
	host.nodeCfg[localServerID] = nc

	ctrl := NewController(host)
	tx := locales.In("en")
	renderBound := func(dark bool) *ui.Tester {
		tt := ui.NewTesterWith(func(c *ui.Context) {
			p := kit.Colors(c.Theme().Dark)
			_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
			c.Root().Background(content)
			ui.Column(c).Fill().Padding(16, 20).Children(func() {
				kit.SettingsCard(c, card, func() {
					ctrl.RenderSettingsMainCard(c, p, card)
				})
			})
		}, 860, 560, ui.TesterOptions{
			Preferences: ui.Preferences{ReduceMotion: true},
		})
		tt.SetDark(dark)
		tt.Frame()
		return tt
	}

	// 1. Custom mode shows BaseURL & APIKey fields.
	tt := renderBound(false)
	if !tt.HasText(tx.ExtTransBackendSourceLabel()) || !tt.HasText(tx.ExtTransBaseURLLabel()) || !tt.HasText(tx.ExtTransAPIKeyLabel()) {
		t.Fatalf("expected Model Service selector plus custom BaseURL/APIKey fields, texts=%v", tt.Texts())
	}

	// 2. Bind to Default AI Provider -> hides standalone BaseURL & APIKey, renders provider summary & default model hint.
	cur := host.nodeCfg[localServerID]
	cur.Translation.ProviderID = kongproto.TranslationProviderDefault
	host.nodeCfg[localServerID] = cur
	tt.Frame()

	if tt.HasText(tx.ExtTransBaseURLLabel()) || tt.HasText(tx.ExtTransAPIKeyLabel()) {
		t.Fatalf("bound mode must hide standalone BaseURL/APIKey fields, texts=%v", tt.Texts())
	}
	if !tt.HasText("http://127.0.0.1:3425/v1") || !tt.HasText(tx.ExtTransModelFollowProviderFmt("magpie-qwen")) {
		t.Fatalf("expected bound provider endpoint & model hint, texts=%v", tt.Texts())
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "translation-bound.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}

	// Trigger RefreshModelsAsync & TestConnectionAsync and verify ProviderID is forwarded with blank BaseURL/APIKey.
	ctrl.RefreshModelsAsync()
	ctrl.TestConnectionAsync()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (gotModelsIn.ProviderID == "" || gotTestIn.ProviderID == "") {
		time.Sleep(5 * time.Millisecond)
	}
	if gotModelsIn.ProviderID != kongproto.TranslationProviderDefault || gotModelsIn.BaseURL != "" || gotModelsIn.APIKey != "" {
		t.Fatalf("expected bound RefreshModelsAsync to send ProviderID only, got %+v", gotModelsIn)
	}
	if gotTestIn.ProviderID != kongproto.TranslationProviderDefault || gotTestIn.BaseURL != "" || gotTestIn.APIKey != "" {
		t.Fatalf("expected bound TestConnectionAsync to send ProviderID only, got %+v", gotTestIn)
	}

	// 3. Disabled provider warning.
	cur = host.nodeCfg[localServerID]
	cur.AI.Providers[0].Enabled = false
	host.nodeCfg[localServerID] = cur
	tt.Frame()
	if !tt.HasText(tx.ExtTransBackendDisabledWarn()) {
		t.Fatalf("expected disabled provider warning, texts=%v", tt.Texts())
	}

	// 4. Missing provider warning.
	cur = host.nodeCfg[localServerID]
	cur.Translation.ProviderID = "deleted-provider"
	host.nodeCfg[localServerID] = cur
	tt.Frame()
	if !tt.HasText(tx.ExtTransBackendMissingWarn()) {
		t.Fatalf("expected missing provider warning, texts=%v", tt.Texts())
	}
}
