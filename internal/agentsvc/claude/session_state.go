//go:build !ios && !android

package claude

import (
	"context"
	"kong/internal/agentsvc"
	"sync"
	"time"
)

type claudeProcLifecycle struct {
	idleExited                bool
	idleTimer                 *time.Timer
	idlePinStartedAt          time.Time
	procEnv                   []string
	startedBinaryRealPath     string
	startedWithModel          string
	startedPinnedAlias        string
	startedContextWindow      string
	startedPluginDirs         []string
	recycleForExtensionChange bool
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
}

type claudeTurnExecState struct {
	activeTurnID       string
	lastTurnID         string
	activeTurnDone     chan struct{}
	activePromptUUID   string
	promptEchoMode     string // "" | "acknowledged" | "early" | "result_only"
	promptStartedSeen  bool
	steersClosed       bool
	userInterrupted    bool
	wasSteered         bool
	heldResult         []byte
	pendingSteers      []pendingClaudeSteer
	pendingCancelMap   map[string]context.CancelFunc
	unansweredTimer    *time.Timer
	retryBudgetErr     string
	retryBudgetTimer   *time.Timer
	rejectedRateLimits map[string]int64 // bucket -> resetsAt unix seconds
	announcedLimits    map[string]bool
}

type claudeStreamDecodeState struct {
	itemSeq              int64
	textStream           agentsvc.TextStreamState
	curMessageID         string
	lastThinkingMsgID    string
	lastThinkingCount    int
	lastThinkingText     string
	lastThinkingPromoted bool
	seenAssistantUUIDs   map[string]struct{}
	emittedMessageUUIDs  map[string]struct{}
	streamBlocks         map[int]*claudeStreamBlockState
	streamedThinking     bool
	streamedText         bool
	emittedAssistantText bool
	compactionItemID     string
	lastMsgUUID          string
}

type claudeTaskTrackerState struct {
	wfProjectMu             sync.Mutex
	inFlightTools           map[string]inFlightClaudeTool
	pendingSubagentLaunches map[string]pendingClaudeSubagentLaunch
	taskTails               map[string]*activeTaskTail
	taskList                map[string]*claudeTaskItem
	taskListOrder           []string
	inFlightSubagents       map[string]string                // taskID -> toolUseID (foreground + background subagents)
	toolUseToTaskID         map[string]string                // toolUseID -> taskID (subagents + background tasks)
	subagents               map[string]*claudeSubagentRecord // taskID -> session-scoped subagent card metadata
	recentForkParents       map[string]*claudeSubagentRecord // forked-command-<skill> -> settled subagent card until turn end
	foregroundTasks         map[string]bool                  // taskID -> true (reconciled on turn end)
	activeBgTasks           map[string]string                // taskID -> description (ONLY genuinely backgrounded commands/subagents/monitors/wakeups)
	monitorTasks            map[string]bool
	scheduledWakeups        map[string]bool
	stopTaskWaiters         map[string]chan struct{}
	turnStepCount           int
	turnHasSubagents        bool
	turnRootModels          map[string]bool
}

type claudeUsageLedgerState struct {
	steeredSegmentUsage claudeTurnUsageAccum
	steeredLedgerUsage  LedgerDeltaUsage
	steeredLedgerValid  bool
	steeredFallbackText string
	modelLedger         ModelLedger
	contextWindows      map[string]int64
	lastTurnUsage       *agentsvc.TokenUsageSnapshot
	curMsgID            string
	curMsgStepCounted   bool
	curMsgUsage         *claudeStreamMessageUsage
	lastStepUsage       *agentsvc.TokenUsageSnapshot
	turnStepCum         agentsvc.TokenUsageSnapshot
	compactionTokens    int64
	hasCompactionTokens bool
	promptCacheTTLMs    int64
	cumUsage            agentsvc.TokenUsageSnapshot
	attachmentBudget    *AttachmentBudget
	stepStartedAt       time.Time
	stepMeasured        bool
	turnMeasuredSteps   int
}
