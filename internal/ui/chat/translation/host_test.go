package translation

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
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
	sheets     bool // selections open as sheets
	speaking   string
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
func (h *fakeTranslationHost) NavigateSubpage(page string) { h.opened = append(h.opened, page) }
func (h *fakeTranslationHost) OpenDeviceSettingsSubpage(serverID, categoryID, subpage string) {
	h.opened = append(h.opened, serverID+" "+categoryID+" "+subpage)
}
func (h *fakeTranslationHost) PostHubUIUpdate(fn func())                    { fn() }
func (h *fakeTranslationHost) InvalidateAllWindows()                        { h.invals++ }
func (h *fakeTranslationHost) Tx() locales.Messages                         { return locales.In("en") }
func (h *fakeTranslationHost) CompactDockedComposer() bool                  { return false }
func (h *fakeTranslationHost) UseAdaptiveSheetViewport() bool               { return h.sheets }
func (h *fakeTranslationHost) ContentFontSize() float32                     { return 14 }
func (h *fakeTranslationHost) ProseLineHeight() float32                     { return 1.5 }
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
func (h *fakeTranslationHost) SubmitOrSteer(blockID, prompt string, steer, skip bool) {
	h.submitted = append(h.submitted, fmt.Sprintf("%s: %s (steer %v, skip %v)", blockID, prompt, steer, skip))
}
func (h *fakeTranslationHost) PromptReferenceSpans(string) []TextSpan { return nil }
func (h *fakeTranslationHost) IsTextSpeakable(text string) bool       { return text != "" }
func (h *fakeTranslationHost) IsSpeakingText(text string) bool        { return h.speaking == text }
func (h *fakeTranslationHost) ToggleSpeakText(text, _ string)         { h.speaking = text }
