//go:build !ios && !android

package claude

import (
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"sync"
	"time"
)

type claudeProcLifecycle struct {
	idleExited            bool
	idle                  *agentsvc.IdleServiceReaper
	procEnv               []string
	cliMarker             string
	cliSpawnedAt          time.Time
	resumedProcess        bool
	pendingSelection      *agentproto.ExecutionProfile
	startedBinaryRealPath string
	startedWithModel      string
	startedPinnedAlias    string
	startedContextWindow  string
	startedClaudeVersion  string
	startedPluginDirs     []string
	// wantedPluginDirs are the plugin folders found when the project was last
	// looked through, and findingPlugins tells that it is right now.
	wantedPluginDirs          []string
	findingPlugins            bool
	recycleForExtensionChange bool
	servicePinned             bool
}

type claudeMCPSessionState struct {
	mcpEndpointURL          string
	mcpBearerToken          string
	mcpCapabilities         map[string]bool
	mcpElicitationGrants    map[string]map[string]any
	checkMCPSignIns         bool
	allowedTools            []string
	disallowedTools         []string
	requestedPermissionMode string
	openedPermissionMode    string
	activePermissionMode    string
	receivedInit            bool
	openedNativeThread      bool
}

type claudeTurnExecState struct {
	starting           bool
	activeTurnID       string
	lastTurnID         string
	activeTurnDone     chan struct{}
	activePromptUUID   string
	turnPromptUUIDs    map[string]struct{}
	promptEchoMode     string // "" | "acknowledged" | "early" | "result_only"
	promptStartedSeen  bool
	steersClosed       bool
	userInterrupted    bool
	wasSteered         bool
	heldResult         *protocol.ResultFrame
	pendingSteers      []pendingClaudeSteer
	unansweredTimer    *time.Timer
	retryBudgetErr     string
	retryBudgetTimer   *time.Timer
	retryBudgetGen     uint64
	rejectedRateLimits map[string]int64 // bucket -> resetsAt unix seconds
	announcedLimits    map[string]bool
}

type claudeStreamDecodeState struct {
	itemSeq                int64
	textStream             agentsvc.TextStreamState
	curMessageID           string
	lastThinkingMsgID      string
	lastThinkingCount      int
	lastThinkingText       string
	lastThinkingPromoted   bool
	streamThinkingCount    int
	deferredThinkingText   string
	streamPromotedThinking string
	seenAssistantUUIDs     map[string]struct{}
	emittedMessageUUIDs    map[string]struct{}
	streamBlocks           map[int]*claudeStreamBlockState
	streamedThinking       bool
	streamedText           bool
	emittedAssistantText   bool
	compactionItemID       string
	lastMsgUUID            string
	anchorTurnID           string // the turn anchorPrompt and anchorEnd belong to
	anchorPrompt           string
	anchorEnd              string // the turn's newest top-level answer message
}

type claudeTaskTrackerState struct {
	wfProjectMu                  sync.Mutex
	inFlightTools                map[string]inFlightClaudeTool
	pendingSubagentLaunches      map[string]pendingClaudeSubagentLaunch
	pendingSubagentFrames        map[string][]pendingSubagentFrame
	forkedSkillPollers           map[string]*forkedSkillPoller
	heldForkedSkillNotifications map[string]heldForkedSkillNotification
	taskTails                    map[string]*activeTaskTail
	taskChecklist                protocol.TaskChecklistState
	inFlightSubagents            map[string]string                // taskID -> toolUseID (foreground + background subagents)
	toolUseToTaskID              map[string]string                // toolUseID -> taskID (subagents + background tasks)
	subagents                    map[string]*claudeSubagentRecord // taskID -> session-scoped subagent card metadata
	recentForkParents            map[string]*claudeSubagentRecord // forked-command-<skill> -> settled subagent card until turn end
	foregroundTasks              map[string]bool                  // taskID -> true (reconciled on turn end)
	ignoredTaskIds               map[string]bool                  // non-subagent Claude taskIDs whose task_progress must not route into subagents
	activeBgTasks                map[string]string                // taskID -> description (ONLY genuinely backgrounded commands/subagents/monitors/wakeups)
	subagentOwnedTasks           map[string]bool                  // taskID -> true for background tasks a subagent launched; their notices never wake the main thread
	heldWakeNotifications        map[string]bool                  // wake-eligible background taskIDs settled mid-reply that must keep idle pin across turn result
	bgTaskStartedAt              map[string]time.Time
	bgTaskLastActivityAt         map[string]time.Time
	bgTaskExtendedUntil          time.Time
	bgTaskStalledSinceMs         int64
	bgTaskStall                  *agentproto.SessionStallState
	bgWatchdogTimer              *time.Timer
	bgWatchdogGen                uint64
	monitorCallIDs               map[string]bool // tool_use IDs for Monitor calls even when reported as local_bash
	monitorTasks                 map[string]bool
	scheduledWakeups             map[string]bool
	claudeCrons                  map[string]agentproto.ClaudeCronJob
	stopTaskWaiters              map[string]chan struct{}
	pendingWakeupUntil           time.Time
	pendingWakeupTimer           *time.Timer
	pendingWakeupGen             uint64
	turnStepCount                int
	turnHasSubagents             bool
	turnRootModels               map[string]bool
}

type claudeUsageLedgerState struct {
	steeredSegmentUsage claudeTurnUsageAccum
	steeredLedgerUsage  protocol.LedgerDeltaUsage
	steeredLedgerValid  bool
	steeredFallbackText string
	modelLedger         protocol.ModelLedger
	contextWindows      map[string]int64
	lastTurnUsage       *agentproto.TokenUsageSnapshot
	curMsgID            string
	curMsgStepCounted   bool
	curMsgUsage         *claudeStreamMessageUsage
	lastStepUsage       *agentproto.TokenUsageSnapshot
	turnStepCum         agentproto.TokenUsageSnapshot
	compactionTokens    int64
	hasCompactionTokens bool
	promptCacheTTLMs    int64
	cumUsage            agentproto.TokenUsageSnapshot
	attachmentBudget    *protocol.AttachmentBudget
	stepStartedAt       time.Time
	stepMeasured        bool
	turnMeasuredSteps   int
}
