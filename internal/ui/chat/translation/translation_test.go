package translation

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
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
func (h *fakeTranslationHost) RuntimeReady() bool                                            { return false }
func (h *fakeTranslationHost) EffectiveSettingsTarget() string                               { return "local" }
func (h *fakeTranslationHost) SettingsTargetLabel(_ locales.Messages, targetID string) string {
	return targetID
}
func (h *fakeTranslationHost) HasControlBackendFor(string) bool { return false }
func (h *fakeTranslationHost) TargetNodeID(id string) string    { return id }
func (h *fakeTranslationHost) CallNode(context.Context, string, string, any, any) (uint64, error) {
	return 0, nil
}
func (h *fakeTranslationHost) NavigateSubpage(string)               {}
func (h *fakeTranslationHost) OpenSettingsCategory(string)          {}
func (h *fakeTranslationHost) PostHubUIUpdate(fn func())            { fn() }
func (h *fakeTranslationHost) InvalidateAllWindows()                { h.invals++ }
func (h *fakeTranslationHost) InvalidateSettingsViews()             {}
func (h *fakeTranslationHost) Tx(*ui.Context) locales.Messages      { return locales.In("en") }
func (h *fakeTranslationHost) Messages() locales.Messages           { return locales.In("en") }
func (h *fakeTranslationHost) IsDesktopPlatform() bool              { return true }
func (h *fakeTranslationHost) CompactDockedComposer() bool          { return false }
func (h *fakeTranslationHost) UseGlassMaterial() bool               { return false }
func (h *fakeTranslationHost) UseAdaptiveSheetViewport() bool       { return false }
func (h *fakeTranslationHost) MotionDisabled(*ui.Context) bool      { return true }
func (h *fakeTranslationHost) ContentFontSize() float32             { return 14 }
func (h *fakeTranslationHost) ProseLineHeight() float32             { return 1.5 }
func (h *fakeTranslationHost) ConfigureAdaptiveDialog(*ui.Context, ui.Element, ui.Element, float32) (bool, float32) {
	return false, 0
}
func (h *fakeTranslationHost) StyleAdaptiveDialogPanel(*ui.Context, ui.Element, bool, ui.Color) {}
func (h *fakeTranslationHost) BindAdaptiveSheetGesture(*ui.Context, ui.Element, ui.Element, string, bool, func(), ui.Color) bool {
	return false
}
func (h *fakeTranslationHost) TouchHapticLight(*ui.Context)                    {}
func (h *fakeTranslationHost) IsSubagentOrSwarmSession(string) bool            { return false }
func (h *fakeTranslationHost) ItemTextForTranslation(string, string) string    { return "" }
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
func (h *fakeTranslationHost) IsTextSpeakable(string) bool              { return false }
func (h *fakeTranslationHost) IsSpeakingText(string) bool               { return false }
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
