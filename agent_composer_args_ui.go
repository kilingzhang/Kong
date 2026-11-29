package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

type agentComposerDeckArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	surf          kit.AgentSurfaceSpec
	tx            locales.Messages
	m             kit.UIMetrics
	blk           *UIBlock
	blockID       string
	pv            *agentPaneView
	sv            *agentSessionView
	sess          agentproto.Session
	projectRoot   string
	effModel      string
	effEngine     string
	shownEffort   string
	barHeight     float32
	isFast        bool
	running       bool
	disableMotion bool
}

type agentCitationCardArgs struct {
	t                 *ui.Theme
	p                 kit.Palette
	tones             agentTones
	tx                locales.Messages
	blockID           string
	projectRoot       string
	key               string
	text              string
	pv                *agentPaneView
	mdOpts            *markdown.Options
	item              *agentRenderItem
	cit               citation.Citation
	altCit            *citation.Citation
	refs              []agentPromptReference
	translatedQuote   string
	translatedComment string
	sidebarPreview    bool
}

type agentEffortSliderArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	surf          kit.AgentSurfaceSpec
	tx            locales.Messages
	blk           *UIBlock
	s             *agentEffortSliderState
	opts          []kit.SelectOption
	recIdx        int
	maxIdx        int
	disableMotion bool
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
	dark          bool
	pal           kit.Palette
	disableMotion bool
}

type agentMemoryCiteArgs struct {
	t           *ui.Theme
	p           kit.Palette
	surf        kit.AgentSurfaceSpec
	tones       agentTones
	tx          locales.Messages
	blockID     string
	projectRoot string
	itemKey     string
	serverID    string
	threadID    string
	count       int
	cit         *agentproto.MemoryCitationMeta
	card        *agentMemoryCitationCard
	sheet       bool
}

type agentComposerTriggerArgs struct {
	blk         *UIBlock
	pv          *agentPaneView
	proj        agentproto.Project
	hasProj     bool
	effModel    string
	shownEffort string
	effSandbox  string
	tx          locales.Messages
	local       *agentComposerSmartLocal
	trig        agentComposerTrigger
	item        agentComposerPopupItem
	fromKey     bool
}

type agentTurnEnqueueReq struct {
	blockID         string
	sessionID       string
	prompt          string
	engine          string
	model           string
	effort          string
	sandboxMode     string
	serviceTier     string
	attachments     []string
	media           []agentproto.MediaInput
	skills          []agentproto.SkillInput
	mentions        []agentproto.MentionInput
	priority        bool
	skipTranslation bool
}

type agentUserMsgBodyArgs struct {
	tones          agentTones
	p              kit.Palette
	tx             locales.Messages
	sv             *agentSessionView
	location       agentUserMessageLocation
	item           *agentRenderItem
	sidebarPreview bool
}

type agentRunningClusterArgs struct {
	p             kit.Palette
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	local         *agentComposerSmartLocal
	actionSize    float32
	hasContent    bool
	disableMotion bool
	fireWithMode  func(string, bool)
	onInterrupt   func()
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

type agentUserInputCardArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	sv            *agentSessionView
	st            *agentDeckUIState
	req           agentproto.PendingRequest
	disableMotion bool
	closing       bool
}

type agentTurnCopyOpts struct {
	tones         agentTones
	p             kit.Palette
	btnKey        string
	swapKey       string
	copyLabel     string
	copiedLabel   string
	textToCopy    string
	copied        bool
	disableMotion bool
	sv            *agentSessionView
	itemID        string
}

type agentRollbackViewArgs struct {
	t        *ui.Theme
	p        kit.Palette
	tones    agentTones
	surf     kit.AgentSurfaceSpec
	listMaxH float32
}

type agentMinimalTraceArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	pv            *agentPaneView
	blockID       string
	sv            *agentSessionView
	gs            *agentTimelineGroupState
	sessTurnStart int64
	projectRoot   string
	traceKey      string
	seg           agentTurnSegment
	sum           agentTurnTraceSummary
	groups        []agentTimelineGroup
	tick          bool
}

type agentMinimalWorkRenderArgs struct {
	allWorkItems     []*agentRenderItem
	liveThoughtItems []*agentRenderItem
	activeTool       *agentRenderItem
	mdOpts           *markdown.Options
	elapsedMs        int64
}

type swarmMemberSpriteOpts struct {
	size          float32
	dark          bool
	p             kit.Palette
	role          string
	archetype     string
	status        string
	disableMotion bool
}

type swarmBoardPanelArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	sessID        string
	vb            *agentSwarmBoardView
	sv            *agentSessionView
	st            *swarmBoardUIState
	shots         []swarmScreenshotEntry
	disableMotion bool
}

type citationToolbarArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones agentTones
	tx    locales.Messages
	blk   *UIBlock
	pv    *agentPaneView
}

type panelSelectionOverlayArgs struct {
	t          *ui.Theme
	p          kit.Palette
	tones      agentTones
	tx         locales.Messages
	blk        *UIBlock
	ownerChat  *UIBlock
	surfaceKey string
}

type agentMarkdownLinkArgs struct {
	pv          *agentPaneView
	blockID     string
	serverID    string
	projectRoot string
	remoteFS    bool
	tx          locales.Messages
}

type agentMarkdownOptsArgs struct {
	t           *ui.Theme
	p           kit.Palette
	tones       agentTones
	ct          agentCardPalette
	pv          *agentPaneView
	blockID     string
	projectRoot string
	tx          locales.Messages
}

type agentUserBubbleBoxArgs struct {
	tones       agentTones
	p           kit.Palette
	tx          locales.Messages
	sv          *agentSessionView
	blockID     string
	projectRoot string
	item        *agentRenderItem
	paneW       float32
}

type agentTurnMinimapArgs struct {
	p       kit.Palette
	tones   agentTones
	tx      locales.Messages
	blockID string
	pv      *agentPaneView
	colMaxW float32
	lane    chatCanvasLane
}

type agentNewSessionPaneArgs struct {
	t          *ui.Theme
	p          kit.Palette
	tones      agentTones
	m          kit.UIMetrics
	tx         locales.Messages
	blk        *UIBlock
	pv         *agentPaneView
	proj       agentproto.Project
	sess       agentproto.Session
	hasSession bool
	paneW      float32
}

type agentEmptyPaneArgs struct {
	t     *ui.Theme
	tones agentTones
	p     kit.Palette
	m     kit.UIMetrics
	tx    locales.Messages
	blk   *UIBlock
	pv    *agentPaneView
}

type imageEditorToolbarBtnOpts struct {
	key     string
	label   string
	size    float32
	active  bool
	enabled bool
	accent  ui.Color
	action  func()
}

type agentUserMetaRowArgs struct {
	tones       agentTones
	p           kit.Palette
	tx          locales.Messages
	blockID     string
	item        *agentRenderItem
	sv          *agentSessionView
	turnHovered bool
}

type projectMonogramOpts struct {
	dark     bool
	p        kit.Palette
	name     string
	size     float32
	radius   float32
	fontSize float32
	errState bool
}

type agentCompanionHeaderArgs struct {
	p                kit.Palette
	tones            agentTones
	tx               locales.Messages
	wl               *workspaceLayout
	blk              *UIBlock
	sess             agentproto.Session
	leafW            float32
	headerActionTone ui.Color
	showUnzoom       bool
	showClose        bool
}

type agentComposerSkillPreviewArgs struct {
	t         *ui.Theme
	p         kit.Palette
	tones     agentTones
	tx        locales.Messages
	blk       *UIBlock
	pv        *agentPaneView
	proj      agentproto.Project
	hasProj   bool
	popupOpen bool
	local     *agentComposerSmartLocal
}

type agentStopTaskButtonOpts struct {
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	keyPrefix     string
	confirmKey    string
	hint          string
	padX          float32
	marginLeft    float32
	disableMotion bool
	onConfirm     func()
}

type agentComposerPaneArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones agentTones
	tx    locales.Messages
	blk   *UIBlock
	pv    *agentPaneView
	sess  agentproto.Session
	paneW float32
}

type agentSchedulerEventCardArgs struct {
	t       *ui.Theme
	p       kit.Palette
	tones   agentTones
	tx      locales.Messages
	sv      *agentSessionView
	blockID string
	item    *agentRenderItem
}

type agentToolCardArgs struct {
	t           *ui.Theme
	p           kit.Palette
	tones       agentTones
	tx          locales.Messages
	traceMdOpts *markdown.Options
	pv          *agentPaneView
	blockID     string
	sv          *agentSessionView
	projectRoot string
	item        *agentRenderItem
	image       *agentImageView
}

type agentTraceToolStepArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	traceMdOpts   *markdown.Options
	pv            *agentPaneView
	blockID       string
	sv            *agentSessionView
	projectRoot   string
	item          *agentRenderItem
	glintProg     float32
	showStepTimer bool
}

type agentTurnOmittedArgs struct {
	sessionID string
	turnID    string
	om        *agentTurnOmittedState
	sv        *agentSessionView
	tones     agentTones
	p         kit.Palette
	tx        locales.Messages
}

type agentItemPullStatusArgs struct {
	t         *ui.Theme
	p         kit.Palette
	tones     agentTones
	tx        locales.Messages
	sessionID string
	sv        *agentSessionView
	item      *agentRenderItem
	key       string
}

type worktreeSetupCardArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones agentTones
	surf  kit.AgentSurfaceSpec
	tx    locales.Messages
	blk   *UIBlock
	pv    *agentPaneView
	sess  agentproto.Session
	snap  *agentproto.WorktreeSetupSnapshot
}
