package translation

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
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

// MdOptsKey caches resolved markdown theme parameters for bilingual subtext rendering.
type MdOptsKey struct {
	Inited      bool
	Dark        bool
	UIFont      string
	MonoFont    string
	FontSize    float32
	LineHeight  float32
	TextColor   ui.Color
	MutedColor  ui.Color
	AccentColor ui.Color
	CardBg      ui.Color
	CardBorder  ui.Color
}

// BilingualCache caches bilingual markdown options per theme polarity and trace depth.
type BilingualCache struct {
	MdOpts      [2]*markdown.Options
	TraceMdOpts [2]*markdown.Options
	MdKeys      [2]MdOptsKey
	TraceMdKeys [2]MdOptsKey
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
	CopiedUntil  time.Time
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
	Bilingual      BilingualCache
}

// ItemSnapshot carries only the immutable item fields needed by translation rendering/RPC.
type ItemSnapshot struct {
	Key               string
	ID                string
	Kind              string
	Status            string
	Text              string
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
	ServerID      string
	SessionID     string
	Engine        string
	Prompt        string
	IsSteer       bool
	IsEnqueue     bool
	SkipTransform bool
}

// BeforeSendResult describes the pass-through prompt result on the stateless client.
type BeforeSendResult struct {
	SentPrompt   string
	UserOverlay  *agentproto.TurnItemOverlay
	ExtraContext string
}

// SideOrbOpts configures rendering of the floating chat translation orb and popover.
type SideOrbOpts struct {
	T              *ui.Theme
	P              kit.Palette
	Secondary      ui.Color
	Tertiary       ui.Color
	CardBorder     ui.Color
	Tx             locales.Messages
	BlockID        string
	SessionID      string
	EffEngine      string
	Pane           *PaneState
	Draft          string
	BottomOffset   float32
	PopoverSolidBg bool
	HasMessages    bool
}

// HoverBtnOpts configures the per-message hover Translate button.
type HoverBtnOpts struct {
	P             kit.Palette
	Secondary     ui.Color
	Tx            locales.Messages
	SessionID     string
	Engine        string
	Item          ItemSnapshot
	DisableMotion bool
}

// AssistantOverlayOpts configures inline assistant translation loading/error/expressions UI.
type AssistantOverlayOpts struct {
	T             *ui.Theme
	P             kit.Palette
	Secondary     ui.Color
	Tertiary      ui.Color
	CardBg        ui.Color
	CardBorder    ui.Color
	Tx            locales.Messages
	Pane          *PaneState
	SessionID     string
	EffEngine     string
	Item          ItemSnapshot
	DisableMotion bool
}

// ExpressionsCardOpts configures the collapsible expressions vocabulary card.
type ExpressionsCardOpts struct {
	T          *ui.Theme
	P          kit.Palette
	Secondary  ui.Color
	Tertiary   ui.Color
	CardBg     ui.Color
	CardBorder ui.Color
	Tx         locales.Messages
	Pane       *PaneState
	ItemKey    string
	Phrases    []agentproto.TranslationPhrase
}

// BilingualOpts configures aligned bilingual block rendering.
type BilingualOpts struct {
	T          *ui.Theme
	P          kit.Palette
	Secondary  ui.Color
	Tertiary   ui.Color
	CardBg     ui.Color
	CardBorder ui.Color
	BlockID    string
	Pane       *PaneState
	KeyPrefix  string
	Item       ItemSnapshot
	RenderText string
	MdOpts     *markdown.Options
	Trace      bool
}

// SelectionPopupWithOpts configures floating selection translation popup rendering.
type SelectionPopupWithOpts struct {
	T             *ui.Theme
	P             kit.Palette
	Secondary     ui.Color
	Tertiary      ui.Color
	CardBg        ui.Color
	CardBorder    ui.Color
	PopoverBorder ui.Color
	Tx            locales.Messages
	KeyID         string
	Pop           *SelectionPopup
	Dismiss       func()
	Retry         func()
	DisableMotion bool
}

// Host provides application services, node config RPC, and UI styling hooks for translation.
type Host interface {
	Prefs() *prefs.TranslationPluginPreferences
	PreferencesChanged()
	NodeConfigFor(target string) (kongproto.NodeConfig, bool)
	StoreNodeConfig(target string, nc kongproto.NodeConfig)
	PushNodeConfigAsync(target string, nc kongproto.NodeConfig, apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error))
	MutateNodeConfigAsync(target string, mutate func(*kongproto.NodeConfig), apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error))
	FetchNodeConfigAsync(target string, onDone func(kongproto.NodeConfig, error))

	RuntimeReady() bool
	EffectiveSettingsTarget() string
	SettingsTargetLabel(tx locales.Messages, targetID string) string
	HasControlBackendFor(target string) bool
	TargetNodeID(serverID string) string
	CallNode(ctx context.Context, nodeID, method string, params, out any) (uint64, error)
	NavigateSubpage(subpage string)
	OpenSettingsCategory(catID string)

	PostHubUIUpdate(fn func())
	InvalidateAllWindows()
	InvalidateSettingsViews()
	Tx(c *ui.Context) locales.Messages
	Messages() locales.Messages

	IsDesktopPlatform() bool
	CompactDockedComposer() bool
	UseGlassMaterial() bool
	UseAdaptiveSheetViewport() bool
	MotionDisabled(c *ui.Context) bool
	ContentFontSize() float32
	ProseLineHeight() float32
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, sheet bool, borderColor ui.Color)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, key string, sheet bool, onDismiss func(), borderColor ui.Color) bool
	TouchHapticLight(c *ui.Context)

	IsSubagentOrSwarmSession(sessionID string) bool
	ItemTextForTranslation(sessionID, itemID string) string
	ApplyDirectItemOverlay(sessionID, itemID string, ov *agentproto.TurnItemOverlay)
	DeleteDirectItemOverlay(sessionID, itemID string)
	UserOriginalPromptInSession(sessionID, sent string) string
	ScheduleClientCacheSaveSession(sessionID string)
	FormatError(err error) string

	SubmitOrSteer(blockID, prompt string, steerNow, skipTranslation bool)
	PromptReferenceSpans(text string) []TextSpan
	RegisterBilingualCitationElement(c *ui.Context, p kit.Palette, blockID, itemID string, mdEl ui.Element)
	NoteStreamReveal(blockID string, el ui.Element)
	TurnFooterActionSize(c *ui.Context) (float32, float32)
	StyleTurnGhostAction(c *ui.Context, btn ui.Element, p kit.Palette, activeAccent, disableMotion bool) ui.Element
	IsTextSpeakable(text string) bool
	IsSpeakingText(text string) bool
	ToggleSpeakText(c *ui.Context, text, lang string)
}

func mapBoolInt(b bool, tVal, fVal int) int {
	if b {
		return tVal
	}
	return fVal
}

func normalizeServerID(id string) string {
	s := id
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	if s == "" || s == localServerID {
		return localServerID
	}
	return s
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
