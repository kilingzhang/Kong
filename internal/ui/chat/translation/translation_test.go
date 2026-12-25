package translation

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"slices"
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
	opened     []string // settings pages
	target     string   // the device whose settings show, "" for this one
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
func (h *fakeTranslationHost) EffectiveSettingsTarget() string                                { return cmp.Or(h.target, "local") }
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
func (h *fakeTranslationHost) NavigateSubpage(string) {}
func (h *fakeTranslationHost) OpenDeviceSettingsSubpage(serverID, categoryID, subpage string) {
	h.opened = append(h.opened, serverID+" "+categoryID+" "+subpage)
}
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
func (h *fakeTranslationHost) IsSubagentSession(string) bool                { return false }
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
func (h *fakeTranslationHost) KeepFollowing(string)                   {}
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
		ctrl.RenderReply(c, ReplyOpts{
			T: t, P: p, Secondary: p.Text, Tertiary: p.Text.Alpha(0.6),
			Key: "bilingual-citation", Text: english, Reading: ctrl.ItemReading(item), MdOpts: opts,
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

type fakeRequestOverlayTarget struct {
	reqOverlays  map[string]map[string]*agentproto.TurnItemOverlay
	itemOverlays map[string]*map[string]*agentproto.TurnItemOverlay
	bumps        int
}

func (f *fakeRequestOverlayTarget) SessionID() string { return "sess-req-1" }
func (f *fakeRequestOverlayTarget) FindByID(itemID string) (*map[string]*agentproto.TurnItemOverlay, bool) {
	p, ok := f.itemOverlays[itemID]
	return p, ok
}
func (f *fakeRequestOverlayTarget) FindAndNormalizeUser(string, string, string, string) (*map[string]*agentproto.TurnItemOverlay, bool) {
	return nil, false
}
func (f *fakeRequestOverlayTarget) BumpContentSeq() { f.bumps++ }
func (f *fakeRequestOverlayTarget) ApplyRequestOverlay(requestID, pid string, ov *agentproto.TurnItemOverlay) bool {
	if ov == nil {
		return false
	}
	if strings.EqualFold(ov.Status, "canceled") {
		if m := f.reqOverlays[requestID]; m != nil {
			delete(m, pid)
			return true
		}
		return false
	}
	if f.reqOverlays[requestID] == nil {
		f.reqOverlays[requestID] = make(map[string]*agentproto.TurnItemOverlay)
	}
	f.reqOverlays[requestID][pid] = ov.Clone()
	return true
}

func TestRequestTranslationDeduplicatesAndAppliesOverlayEvents(t *testing.T) {
	host := newFakeTranslationHost()
	nc := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
	nc.Translation.Enabled = true
	nc.Translation.Plugin.Enabled = true
	nc.Translation.Plugin.Configured = true
	nc.Translation.Plugin.DefaultEnabled = true
	host.nodeCfg[localServerID] = nc

	var calls int
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	host.callNodeFn = func(_ context.Context, _ string, method string, params, out any) error {
		if method == "plugin.translation.retranslate_request" {
			calls++
			in := params.(kongrpc.TranslationRetranslateRequestInput)
			if in.RequestID != "req-1" {
				t.Fatalf("unexpected request id: %q", in.RequestID)
			}
			raw, _ := json.Marshal(map[string]any{"queued": true})
			_ = json.Unmarshal(raw, out)
			started <- struct{}{}
			<-release
		}
		return nil
	}
	ctrl := NewController(host)
	req := agentproto.PendingRequest{
		ID:        "req-1",
		SessionID: "sess-req-1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{ID: "q1", Question: "Proceed?"}},
	}
	// Repeat calls while queued must deduplicate to a single RPC.
	ctrl.RequestPendingRequestTranslation("sess-req-1", req, false)
	ctrl.RequestPendingRequestTranslation("sess-req-1", req, false)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for first retranslate_request call")
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	if calls != 1 {
		t.Fatalf("expected deduplicated 1 RPC call while in-flight, got %d", calls)
	}

	itemMap := map[string]*agentproto.TurnItemOverlay{}
	target := &fakeRequestOverlayTarget{
		reqOverlays:  map[string]map[string]*agentproto.TurnItemOverlay{},
		itemOverlays: map[string]*map[string]*agentproto.TurnItemOverlay{"answered-input:req-1": &itemMap},
	}
	ctrl.ApplyExtensionOverlayEvent(target, agentproto.SessionEvent{
		SessionID: "sess-req-1",
		RequestID: "req-1",
		ItemID:    "answered-input:req-1",
		Type:      agentproto.SessionEventExtensionOverlay,
		SessionEventExtensions: agentproto.SessionEventExtensions{
			Overlay: &agentproto.TurnItemOverlay{
				PluginID: PluginID,
				Kind:     "request_translation",
				Status:   "ready",
				Questions: []agentproto.QuestionTranslation{
					{ID: "q1", Question: "是否继续？"},
				},
			},
		},
	})
	if target.bumps != 1 {
		t.Fatalf("expected BumpContentSeq once, got %d", target.bumps)
	}
	if target.reqOverlays["req-1"][PluginID] == nil || target.reqOverlays["req-1"][PluginID].Questions[0].Question != "是否继续？" {
		t.Fatalf("expected request overlay stored, got %+v", target.reqOverlays)
	}
	if itemMap[PluginID] == nil || itemMap[PluginID].Questions[0].Question != "是否继续？" {
		t.Fatalf("expected answered-input item overlay stored, got %+v", itemMap)
	}
	ctrl.Mu.Lock()
	inFlightLeft := len(ctrl.InFlightRequests)
	ctrl.Mu.Unlock()
	if inFlightLeft != 0 {
		t.Fatalf("expected terminal overlay event to clear InFlightRequests, got %d", inFlightLeft)
	}
}

func TestTranslateDocumentFallsBackToThisDevice(t *testing.T) {
	type result struct {
		translated []string
		errText    string
	}
	h := newFakeTranslationHost()
	c := NewController(h)
	ask := func(ctx context.Context, answer func(nodeID string, in kongrpc.MeshTranslateInvokeInput) ([]string, error)) chan result {
		h.callNodeFn = func(_ context.Context, nodeID, method string, params, out any) error {
			in := params.(kongrpc.MeshTranslateInvokeInput)
			if method != "plugin.translation.translate" || !in.Document || in.ContextHint != "# Guide" {
				t.Errorf("asked %s with %+v", method, in)
			}
			translated, err := answer(nodeID, in)
			out.(*kongrpc.MeshTranslateInvokeOutput).BatchTranslated = translated
			return err
		}
		done := make(chan result, 1)
		c.TranslateDocument(ctx, DocumentRequest{TargetNodeID: "mac-2", Pieces: []string{"One", "Two"}, Outline: "# Guide"},
			func(translated []string, errText string) { done <- result{translated, errText} })
		return done
	}

	got := <-ask(context.Background(), func(nodeID string, in kongrpc.MeshTranslateInvokeInput) ([]string, error) {
		if nodeID == "mac-2" {
			return nil, errors.New("offline")
		}
		return []string{"一", ""}, nil
	})
	if got.errText != "" || !slices.Equal(got.translated, []string{"一", ""}) {
		t.Errorf("with the file's computer offline: %+v", got)
	}

	got = <-ask(context.Background(), func(string, kongrpc.MeshTranslateInvokeInput) ([]string, error) { return []string{"一"}, nil })
	if got.errText == "" || got.translated != nil {
		t.Errorf("a miscounted answer was taken: %+v", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := ask(ctx, func(string, kongrpc.MeshTranslateInvokeInput) ([]string, error) {
		cancel()
		return []string{"一", "二"}, nil
	})
	select {
	case got := <-done:
		t.Errorf("a closed document got %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestTranslationLinksOpenTheRightComputer checks that a chat's translation
// menu opens the plugin's page of the chat's computer, and that managing the
// providers from another computer's page stays on that computer.
func TestTranslationLinksOpenTheRightComputer(t *testing.T) {
	tx := locales.In("en")
	click := func(host *fakeTranslationHost, label, want string, w, h int, view func(c *ui.Context)) {
		t.Helper()
		tt := ui.NewTesterWith(view, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		tt.Frame()
		tt.Frame()
		btn, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("no %q button: %q", label, tt.Texts())
		}
		tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
		tt.Frame()
		if !slices.Equal(host.opened, []string{want}) {
			t.Fatalf("%q opened %q, want %q", label, host.opened, want)
		}
	}

	host := newFakeTranslationHost()
	ctrl := NewController(host)
	pane := &PaneState{ScopeMenuOpen: true}
	click(host, tx.ChatTransSettings(), "studio tools translation", 800, 700, func(c *ui.Context) {
		p := kit.Colors(false)
		orb := ui.Box(c.Key("orb")).Absolute().Right(20).Bottom(20).Size(34, 34)
		ctrl.renderSideOrbPopover(c, orb, SideOrbOpts{T: c.Theme(), P: p, Tx: tx, BlockID: "b", SessionID: "@studio/s1", Pane: pane}, true, "Codex", "")
	})

	nc := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
	nc.Translation.Plugin.Enabled, nc.Translation.Enabled = true, true
	host = newFakeTranslationHost()
	host.target, host.nodeCfg["studio"] = "studio", nc
	ctrl = NewController(host)
	click(host, tx.ExtTransBackendManageAction(), "studio agents agent_ai_providers", 860, 560, func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ctrl.RenderSettingsMainCard(c, p, card)
	})
}
