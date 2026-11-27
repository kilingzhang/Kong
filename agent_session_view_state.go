package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"time"
)

type agentSessionHydrateFlags struct {
	diskCacheOnly   bool
	forceRefreshing bool
}

type agentSessionHydrateState struct {
	hydrated       bool
	needsHydrate   bool
	hydrating      bool
	hydrateAttempt int
	hydrateError   bool
	attachInFlight bool
	attachOp       uint64
	attachSeq      uint64
	agentSessionHydrateFlags
	// repairTurns marks settled turns whose cached display overlays were
	// discarded as transient, so the next attach must bypass known-turn trimming
	// and re-fetch them with authoritative overlays.
	repairTurns         map[string]bool
	detachTimer         *time.Timer
	attachDebounceTimer *time.Timer
	lastViewedAt        time.Time
	retryNotice         string
	retryAttempt        int
	retryMax            int
	retryDelayMs        int64
}

type agentSessionOlderPullState struct {
	olderBusy                 bool
	olderError                bool
	olderDeferredActiveTurnID string
	olderUnsupportedGen       uint64
	pullUnsupportedGen        uint64
	activeItemPulls           int
	turnOmitted               map[string]*agentTurnOmittedState
	oldestLoadedTurnID        string
}

type agentSessionDisclosureState struct {
	expandedThoughts    map[string]bool
	timelineGroups      map[string]*agentTimelineGroupState
	workedFor           map[string]bool
	answeredUserInputs  map[string]agentAnsweredUserInput
	expandedUserMsgs    map[string]bool
	userMsgOverflow     map[string]bool
	userMsgMeasured     map[string]bool
	expandedTools       map[string]bool
	expandedToolFull    map[string]bool
	toolCompactHeights  map[string]float32
	toolScrolls         map[string]*ui.ScrollState
	toolNavOpen         map[string]*bool
	schedPromptExpanded map[string]bool
	toolSectionOffsets  map[string][]float32
	disclosureExpandSeq uint64
	turnStartedAtMs     map[string]int64
	turnDurationMs      map[string]int64
	turnCompletedAtMs   map[string]int64
	traceWasRunning     map[string]bool
	traceCompletedAt    map[string]time.Time
	traceLiveElapsedMs  map[string]int64
	traceAutoInherited  map[string]bool
	copiedItemID        string
	copiedToolKey       string
	copiedToolAt        time.Time
}

type agentSessionSavedPaneState struct {
	savedDraft                    string
	savedEngineOverride           string
	savedModelOverride            string
	savedEffortOverride           string
	savedSandboxOverride          string
	savedContextWindowOverride    string
	savedAlwaysThinkingOverride   *bool
	savedUltracodeOverride        *bool
	savedProviderInstanceOverride string
	savedScrollY                  float32
	savedPinnedBottom             bool
	savedAttachments              []string
	savedMedia                    []agentsvc.MediaInput
	savedSelectedSkills           []agentsvc.SkillInput
	savedMentions                 []agentsvc.MentionInput
	savedReqQuestionIdx           int
	savedReqActiveID              string
	savedReqScopeSession          bool
	savedReqDraftAnswers          map[string][]string
	savedReqOtherSelected         map[string]bool
	savedReqOtherText             map[string]string
	savedReqMultiSelect           map[string]bool
	hasSavedPaneState             bool
}

type agentSessionSchedUIState struct {
	orchestratorSoftGateNotice string
	orchestratorPaneUI         *orchestratorPaneUIState
	wireInspectorUI            *wireInspectorUIState
	schedulerEvents            []agentsvc.SchedulerEventMeta
	swarmBoard                 *agentSwarmBoardView
	swarmBoardUI               *swarmBoardUIState
	swarmDeltaInFlight         bool
	swarmDeltaRequestedZero    bool
	swarmDeltaLastAfterSeq     int64
	queuedTurns                []agentsvc.QueuedTurn
	queueEventSeq              uint64
	queueOpInFlight            map[string]bool
	optQueueActions            map[string]string
	optQueueActionBlock        map[string]string
}

type agentSessionTurnCache struct {
	cachedServerInstanceID  string
	cachedSessionUpdatedAt  int64
	turnMetaCacheSeq        uint64
	turnMetaCacheLen        int
	turnMetaFirst           *agentRenderItem
	turnMetaLast            *agentRenderItem
	turnFirstUserPtr        map[string]*agentRenderItem
	turnFirstUserID         map[string]string
	turnStartMsCache        map[string]int64
	turnStepSumMsCache      map[string]int64
	turnHasSteerCache       map[string]bool
	turnHasFinalCache       map[string]bool
	turnRelayChainCache     map[string][]string
	turnRealUserCache       map[string]bool
	turnTrailingRootID      string
	cachedTurnsSeq          uint64
	cachedTurnsLen          int
	cachedTurnsFirst        *agentRenderItem
	cachedTurnsLast         *agentRenderItem
	cachedTurnsActiveID     string
	cachedDisplayTurns      [][]agentTurnSegment
	cachedTurnLabels        []string
	cachedTraceSeq          uint64
	cachedTraceLen          int
	cachedTraceFirst        *agentRenderItem
	cachedTraceLast         *agentRenderItem
	cachedTraceActiveID     string
	cachedTraceStatus       string
	cachedTraceSummary      map[string]agentTurnTraceSummary
	cachedTraceGroups       map[string][]agentTimelineGroup
	cachedResourceDiagnosis agentResourceDiagnosis
}
