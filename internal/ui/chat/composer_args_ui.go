package chat

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

type AgentComposerDeckArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Surf          kit.AgentSurfaceSpec
	Tx            locales.Messages
	Blk           *kit.UIBlock
	BlockID       string
	Pv            *PaneView
	Sv            *SessionView
	Sess          agentproto.Session
	ProjectRoot   string
	EffModel      string
	effEngine     string
	ShownEffort   string
	barHeight     float32
	isFast        bool
	Running       bool
	DisableMotion bool
}

type agentCitationCardArgs struct {
	T                 *ui.Theme
	P                 kit.Palette
	Tones             kit.AgentTones
	Tx                locales.Messages
	BlockID           string
	ProjectRoot       string
	Key               string
	Text              string
	Pv                *PaneView
	mdOpts            *markdown.Options
	Item              *AgentRenderItem
	cit               citation.Citation
	altCit            *citation.Citation
	refs              []AgentPromptReference
	translatedQuote   string
	translatedComment string
	sidebarPreview    bool
	suppressComment   bool
	// pictures are those of the sent message, shown above its text.
	pictures *messagePictures
}

type agentEffortSliderArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Surf          kit.AgentSurfaceSpec
	Tx            locales.Messages
	Blk           *kit.UIBlock
	s             *AgentEffortSliderState
	opts          []kit.SelectOption
	recIdx        int
	maxIdx        int
	DisableMotion bool
	onSelect      func(string)
}

type effortPaintOpts struct {
	trackX        float32
	trackY        float32
	trackW        float32
	trackH        float32
	cx            float32
	cy            float32
	thumbX        float32
	g             float32
	secs          float64
	Dark          bool
	pal           kit.Palette
	DisableMotion bool
}

type agentMemoryCiteArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Surf        kit.AgentSurfaceSpec
	Tones       kit.AgentTones
	Tx          locales.Messages
	BlockID     string
	ProjectRoot string
	itemKey     string
	ServerID    string
	threadID    string
	count       int
	cit         *agentproto.MemoryCitationMeta
	Card        *AgentMemoryCitationCard
	sheet       bool
}

type AgentComposerTriggerArgs struct {
	Blk         *kit.UIBlock
	Pv          *PaneView
	Proj        agentproto.Project
	HasProj     bool
	EffModel    string
	ShownEffort string
	effSandbox  string
	Tx          locales.Messages
	local       *agentComposerSmartLocal
	Trig        AgentComposerTrigger
	Item        AgentComposerPopupItem
	fromKey     bool
}

type AgentTurnEnqueueReq struct {
	BlockID         string
	SessionID       string
	Prompt          string
	clientMessageID string
	Engine          string
	Model           string
	Effort          string
	sandboxMode     string
	ServiceTier     string
	Attachments     []string
	Media           []agentproto.MediaInput
	Skills          []agentproto.SkillInput
	Mentions        []agentproto.MentionInput
	priority        bool
	skipTranslation bool
	preserveDraft   bool
	silent          bool
	// forceSelectionSwitch marks a switch the user already confirmed, so the
	// active turn may be interrupted even when background work is running.
	forceSelectionSwitch bool
	// forceModel marks Model as authoritative even when empty, selecting the
	// provider default instead of inheriting the current model.
	forceModel bool
	// declineRequestIDs are the approval cards the steering message redirects.
	declineRequestIDs []string
}

type agentUserMsgBodyArgs struct {
	Tones          kit.AgentTones
	P              kit.Palette
	Tx             locales.Messages
	Sv             *SessionView
	Pv             *PaneView
	location       UserMessageLocation
	Item           *AgentRenderItem
	sidebarPreview bool
	// hideSteerBadge drops the Steered badge where every message steers,
	// as in a bot chat.
	hideSteerBadge bool
	toBot          bool // it was said to a bot
	// picturesInText leaves pictures as chips in the text, where a row is low.
	picturesInText bool
}

type agentRunningClusterArgs struct {
	P             kit.Palette
	Tx            locales.Messages
	Blk           *kit.UIBlock
	Pv            *PaneView
	local         *agentComposerSmartLocal
	actionSize    float32
	hasContent    bool
	wordless      bool // see composerRow
	DisableMotion bool
	fireWithMode  func(string, bool)
}

type agentRunningClusterRenderState struct {
	actionSize       float32
	scale            float32
	alpha            float32
	sendPressedScale float32
	stopPressedScale float32
	showSendToQueue  bool
	defaultSteer     bool
	primaryLabel     string
	primaryTooltip   string
}

type agentTurnCopyOpts struct {
	Tones         kit.AgentTones
	P             kit.Palette
	btnKey        string
	swapKey       string
	copyLabel     string
	copiedLabel   string
	textToCopy    string
	copied        bool
	DisableMotion bool
	Sv            *SessionView
	ItemID        string
}

type agentRollbackViewArgs struct {
	T        *ui.Theme
	P        kit.Palette
	Tones    kit.AgentTones
	Surf     kit.AgentSurfaceSpec
	listMaxH float32
}

type agentMinimalTraceArgs struct {
	T                   *ui.Theme
	P                   kit.Palette
	Tones               kit.AgentTones
	Tx                  locales.Messages
	Pv                  *PaneView
	BlockID             string
	Sv                  *SessionView
	gs                  *AgentTimelineGroupState
	sessTurnStart       int64
	ProjectRoot         string
	TraceKey            string
	Seg                 AgentTurnSegment
	Sum                 AgentTurnTraceSummary
	Groups              []AgentTimelineGroup
	liveThought         agentLiveThoughtSpan
	previewedThoughtKey string
	tick                bool
}

type citationToolbarArgs struct {
	T     *ui.Theme
	P     kit.Palette
	Tones kit.AgentTones
	Tx    locales.Messages
	Blk   *kit.UIBlock
	Pv    *PaneView
}

type PanelSelectionOverlayArgs struct {
	T          *ui.Theme
	P          kit.Palette
	Tones      kit.AgentTones
	Tx         locales.Messages
	Blk        *kit.UIBlock
	OwnerChat  *kit.UIBlock
	SurfaceKey string
	// Quote takes a quote of the selected text, for a pane with a message box
	// of its own.
	Quote func(text string)
}

type agentMarkdownLinkArgs struct {
	Pv          *PaneView
	BlockID     string
	ServerID    string
	ProjectRoot string
	remoteFS    bool
	Tx          locales.Messages
	Excerpt     bool // a preview inside another control, which has no text links
	// OwnWords says that the user's agent wrote the text, which may then show
	// pictures and videos from the web.
	OwnWords bool
}

type AgentMarkdownOptsArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	Ct          kit.CardPalette
	Pv          *PaneView
	BlockID     string
	ProjectRoot string
	Tx          locales.Messages
}

type agentUserBubbleBoxArgs struct {
	Tones       kit.AgentTones
	P           kit.Palette
	Tx          locales.Messages
	Sv          *SessionView
	Pv          *PaneView
	BlockID     string
	ProjectRoot string
	Item        *AgentRenderItem
	PaneW       float32
}

type agentTurnMinimapArgs struct {
	P       kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	Pv      *PaneView
	ColMaxW float32
	lane    kit.ChatCanvasLane
}

type agentNewSessionPaneArgs struct {
	T          *ui.Theme
	P          kit.Palette
	Tones      kit.AgentTones
	Tx         locales.Messages
	Blk        *kit.UIBlock
	Pv         *PaneView
	Proj       agentproto.Project
	Sess       agentproto.Session
	hasSession bool
	PaneW      float32
}

type AgentEmptyPaneArgs struct {
	T     *ui.Theme
	Tones kit.AgentTones
	P     kit.Palette
	Tx    locales.Messages
	Blk   *kit.UIBlock
	Pv    *PaneView
}

type agentUserMetaRowArgs struct {
	Tones       kit.AgentTones
	P           kit.Palette
	Tx          locales.Messages
	BlockID     string
	Item        *AgentRenderItem
	Sv          *SessionView
	turnHovered bool
}

type agentComposerSkillPreviewArgs struct {
	T         *ui.Theme
	P         kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	Blk       *kit.UIBlock
	Pv        *PaneView
	Proj      agentproto.Project
	HasProj   bool
	popupOpen bool
	local     *agentComposerSmartLocal
}

type AgentStopTaskButtonOpts struct {
	P             kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	KeyPrefix     string
	ConfirmKey    string
	Hint          string
	PadX          float32
	marginLeft    float32
	DisableMotion bool
	OnConfirm     func()
}

type AgentComposerPaneArgs struct {
	T     *ui.Theme
	P     kit.Palette
	Tones kit.AgentTones
	Tx    locales.Messages
	Blk   *kit.UIBlock
	Pv    *PaneView
	Sess  agentproto.Session
	PaneW float32
}

type AgentTraceToolStepArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	traceMdOpts   *markdown.Options
	Pv            *PaneView
	BlockID       string
	Sv            *SessionView
	ProjectRoot   string
	Item          *AgentRenderItem
	glintProg     float32
	showStepTimer bool
	focusedGutter bool
	drawerCompact bool
}

type AgentItemPullStatusArgs struct {
	T         *ui.Theme
	P         kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	SessionID string
	Sv        *SessionView
	Item      *AgentRenderItem
	Key       string
}
