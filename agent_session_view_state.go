package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	"kong/locales"
	"strings"
	"time"
)

type orchestratorPaneUIState = orchestratorui.PaneUIState
type swarmBoardUIState = orchestratorui.SwarmBoardUIState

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
	savedMedia                    []agentproto.MediaInput
	savedSelectedSkills           []agentproto.SkillInput
	savedMentions                 []agentproto.MentionInput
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
	schedulerEvents            []agentproto.SchedulerEventMeta
	swarmBoard                 *agentSwarmBoardView
	swarmBoardUI               *swarmBoardUIState
	swarmDeltaInFlight         bool
	swarmDeltaRequestedZero    bool
	swarmDeltaLastAfterSeq     int64
	queuedTurns                []agentproto.QueuedTurn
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
	turnRelayChainCache     map[string][]string
	turnRealUserCache       map[string]bool
	turnTrailingRootID      string
	cachedTurnsSeq          uint64
	cachedTurnsLen          int
	cachedTurnsFirst        *agentRenderItem
	cachedTurnsLast         *agentRenderItem
	cachedTurnsActiveID     string
	cachedTurnsAnsweredLen  int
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

func (a *app) ensureOrchestratorPaneUIState(sessionID string) *orchestratorPaneUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.orchestratorPaneUI == nil {
		sv.schedUI.orchestratorPaneUI = &orchestratorPaneUIState{}
	}
	return sv.schedUI.orchestratorPaneUI
}

func (a *app) ensureSwarmBoardUIState(sessionID string) *swarmBoardUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmBoardUI == nil {
		sv.schedUI.swarmBoardUI = orchestratorui.NewSwarmBoardUIState()
	}
	return sv.schedUI.swarmBoardUI
}

func (a *app) swarmBoardJumpToSeq(sessionID string, seq int64) {
	if sessionID == "" || seq <= 0 {
		return
	}
	st := a.ensureSwarmBoardUIState(sessionID)
	st.HighlightSeq = seq
	st.PendingJumpSeq = seq
	st.PinnedBottom = false
	a.invalidateAllWindows()
}

func (a *app) effectiveSessionOrchestrator(sv *agentSessionView, sess agentproto.Session) *agentproto.OrchestratorState {
	if sv != nil && sv.orchestrator != nil {
		return sv.orchestrator
	}
	return sess.Schedulers.Orchestrator
}

func (a *app) availableComposerOrchestrations(tx locales.Messages) []composerModelRowItem {
	return []composerModelRowItem{
		{
			Engine:          composerScopeOrchestration,
			AgentLabel:      tx.ComposerPickerOrchestration(),
			AgentIcon:       kit.AgentPlanRunIcon,
			Value:           orchestrationIDOrchestrator,
			Label:           tx.SchedOrcCapsuleLabel(),
			Subtitle:        tx.SchedOrcPickerDesc(),
			IsOrchestration: true,
		},
	}
}

func (a *app) activePaneOrchestration(blk *UIBlock, pv *agentPaneView, sv *agentSessionView) (string, *agentproto.OrchestratorState) {
	if blk != nil && blk.SessionID != "" {
		sess, _ := a.agentFindSession(blk.SessionID)
		if orc := a.effectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
			return orchestrationIDOrchestrator, orc
		}
		return "", nil
	}
	if pv != nil && pv.pendingOrchestrationID != "" {
		return pv.pendingOrchestrationID, nil
	}
	return "", nil
}

func (a *app) selectComposerOrchestration(blk *UIBlock, pv *agentPaneView, orchID string, closePopover bool) {
	if pv == nil {
		return
	}
	if strings.ToLower(strings.TrimSpace(orchID)) == orchestrationIDOrchestrator {
		if blk != nil && blk.SessionID != "" {
			sv := a.agent.ensureSessionView(blk.SessionID)
			pv.pendingOrchestrationID = ""
			a.triggerOrchestratorEnable(blk.SessionID, sv, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
			a.ensureOrchestratorSplitOpen(blk.ID, blk.SessionID)
		} else {
			pv.pendingOrchestrationID = orchestrationIDOrchestrator
		}
	}
	pv.pickerUI.modelPickerQuery = ""
	pv.pickerUI.modelListOpen = false
	pv.pickerUI.modelPickerOpen = false
	_ = closePopover
	a.invalidateAllWindows()
}
