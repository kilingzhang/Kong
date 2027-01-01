package translation

import (
	"context"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/locales"

	"github.com/egoist/mygo/ui"
)

const (
	// PluginID identifies Kong's built-in Phrase Translate extension overlays.
	PluginID      = "translation"
	localServerID = "local"
)

// AgentEngines lists supported coding-agent engines for per-agent translation overrides.
var AgentEngines = []string{
	agentproto.EngineCodex,
	agentproto.EngineClaude,
	agentproto.EngineAntigravity,
	agentproto.EngineOpenCode,
	agentproto.EnginePi,
	agentproto.EngineGrok,
	agentproto.EngineKimi,
	agentproto.EngineCursor,
}

// TextSpan denotes a byte range [Start, End) of an embedded prompt reference.
type TextSpan struct {
	Start int
	End   int
}

// SelectionPopup holds the active floating selection-translation state.
type SelectionPopup struct {
	ReqID        uint64
	TargetNodeID string
	SourceText   string
	Direction    string // "en_to_zh" or "zh_to_en"
	Anchor       ui.Rect
	Loading      bool
	Translation  string
	Phrases      []agentproto.TranslationPhrase
	ErrText      string
	cancel       context.CancelFunc
}

// CancelStream cancels any in-flight selection translation RPC stream.
func (p *SelectionPopup) CancelStream() {
	if p != nil && p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
}

// PaneState holds per-pane transient translation state.
type PaneState struct {
	Busy           bool
	ReqSeq         uint64
	Err            string
	FailedDraft    string
	FailedSteer    bool
	ScopeMenuOpen  bool
	ExprExpanded   map[string]bool
	SelectionPopup *SelectionPopup
}

// ItemSnapshot carries only the immutable item fields needed by translation rendering/RPC.
type ItemSnapshot struct {
	Key               string
	ID                string
	Kind              string
	Status            string
	Text              string
	ServerID          string
	Completed         bool
	ExtensionOverlays map[string]*agentproto.TurnItemOverlay
}

// SessionOverlayTarget lets ApplyExtensionOverlayEvent mutate matching session items
// without exposing root session storage structs.
type SessionOverlayTarget interface {
	SessionID() string
	FindByID(itemID string) (*map[string]*agentproto.TurnItemOverlay, bool)
	FindAndNormalizeUser(want, rawWant, orig, rawOrig string) (*map[string]*agentproto.TurnItemOverlay, bool)
	BumpContentSeq()
}

// BeforeSendInput describes a candidate outbound prompt check.
type BeforeSendInput struct {
	ServerID  string
	SessionID string
	Engine    string
	Prompt    string
}

// BeforeSendResult describes the pass-through prompt result on the stateless client.
type BeforeSendResult struct {
	SentPrompt   string
	UserOverlay  *agentproto.TurnItemOverlay
	ExtraContext string
}

// Host is what translation needs from the app around it.
type Host interface {
	TranslationPrefs(serverID string) prefs.TranslationPluginPreferences
	NodeConfigFor(target string) (kongproto.NodeConfig, bool)
	MutateNodeConfigAsync(target string, mutate func(*kongproto.NodeConfig), apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error))
	FetchNodeConfigAsync(target string, onDone func(kongproto.NodeConfig, error))

	RuntimeReady() bool
	EffectiveSettingsTarget() string
	SettingsTargetLabel(tx locales.Messages, targetID string) string
	HasControlBackendFor(target string) bool
	TargetNodeID(serverID string) string
	CallNode(ctx context.Context, nodeID, method string, params, out any) error
	NavigateSubpage(subpage string)
	// OpenDeviceSettingsSubpage opens a page of a category for a device.
	OpenDeviceSettingsSubpage(serverID, categoryID, subpage string)

	PostHubUIUpdate(fn func())
	InvalidateAllWindows()
	Tx() locales.Messages

	CompactDockedComposer() bool
	UseAdaptiveSheetViewport() bool
	ContentFontSize() float32
	ProseLineHeight() float32

	IsSubagentSession(sessionID string) bool
	ItemTextForTranslation(sessionID, itemID string) string
	ApplyDirectItemOverlay(sessionID, itemID string, ov *agentproto.TurnItemOverlay)
	DeleteDirectItemOverlay(sessionID, itemID string)
	UserOriginalPromptInSession(sessionID, sent string) string
	ScheduleClientCacheSaveSession(sessionID string)
	FormatError(err error) string

	SubmitOrSteer(blockID, prompt string, steerNow, skipTranslation bool)
	PromptReferenceSpans(text string) []TextSpan
	IsTextSpeakable(text string) bool
	IsSpeakingText(text string) bool
	ToggleSpeakText(text, lang string)
}

func splitServerEntityID(entityID string) (string, string) {
	for i := 0; i < len(entityID); i++ {
		if entityID[0] == '@' && entityID[i] == '/' && i > 1 {
			return entityID[1:i], entityID[i+1:]
		}
	}
	return localServerID, entityID
}

func qualifyServerEntityID(serverID, rawID string) string {
	if rawID == "" || serverID == "" || serverID == localServerID {
		return rawID
	}
	return "@" + serverID + "/" + rawID
}
