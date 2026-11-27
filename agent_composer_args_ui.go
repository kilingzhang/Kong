package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentsvc"
	"kong/locales"
)

type agentComposerDeckArgs struct {
	t             *ui.Theme
	p             uiPalette
	tones         agentTones
	surf          agentSurfaceSpec
	tx            locales.Messages
	m             UIMetrics
	blk           *UIBlock
	blockID       string
	pv            *agentPaneView
	sv            *agentSessionView
	sess          agentsvc.Session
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
	p                 uiPalette
	tones             agentTones
	tx                locales.Messages
	blockID           string
	projectRoot       string
	key               string
	text              string
	pv                *agentPaneView
	mdOpts            *markdown.Options
	item              *agentRenderItem
	cit               assistantCitation
	altCit            *assistantCitation
	refs              []agentPromptReference
	translatedQuote   string
	translatedComment string
	sidebarPreview    bool
}

type agentEffortSliderArgs struct {
	t             *ui.Theme
	p             uiPalette
	tones         agentTones
	surf          agentSurfaceSpec
	tx            locales.Messages
	blk           *UIBlock
	s             *agentEffortSliderState
	opts          []selectOption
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
	pal           uiPalette
	disableMotion bool
}

type agentMemoryCiteArgs struct {
	t           *ui.Theme
	p           uiPalette
	surf        agentSurfaceSpec
	tones       agentTones
	tx          locales.Messages
	blockID     string
	projectRoot string
	itemKey     string
	serverID    string
	threadID    string
	count       int
	cit         *agentsvc.MemoryCitationMeta
	card        *agentMemoryCitationCard
	sheet       bool
}

type agentComposerTriggerArgs struct {
	blk         *UIBlock
	pv          *agentPaneView
	proj        agentsvc.Project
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
	blockID     string
	sessionID   string
	prompt      string
	engine      string
	model       string
	effort      string
	sandboxMode string
	serviceTier string
	attachments []string
	media       []agentsvc.MediaInput
	skills      []agentsvc.SkillInput
	mentions    []agentsvc.MentionInput
	priority    bool
}

type agentUserMsgBodyArgs struct {
	tones          agentTones
	p              uiPalette
	tx             locales.Messages
	sv             *agentSessionView
	location       agentUserMessageLocation
	item           *agentRenderItem
	sidebarPreview bool
}

type agentRunningClusterArgs struct {
	p             uiPalette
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
	p             uiPalette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	sv            *agentSessionView
	st            *agentDeckUIState
	req           agentsvc.PendingRequest
	disableMotion bool
	closing       bool
}

type agentTurnCopyOpts struct {
	tones         agentTones
	p             uiPalette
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
	p        uiPalette
	tones    agentTones
	surf     agentSurfaceSpec
	listMaxH float32
}

type agentMinimalTraceArgs struct {
	t             *ui.Theme
	p             uiPalette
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
	p             uiPalette
	role          string
	archetype     string
	status        string
	disableMotion bool
}

type swarmBoardPanelArgs struct {
	t             *ui.Theme
	p             uiPalette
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
