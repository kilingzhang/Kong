package orchestrator

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ParseOrchestratorCommand parses /orchestrator and /orc slash commands.
func ParseOrchestratorCommand(prompt string) (action, plannerSlot, executorSlot string, ok bool) {
	trimmed := strings.TrimSpace(prompt)
	lower := strings.ToLower(trimmed)
	var rest string
	switch {
	case lower == "/orchestrator" || lower == "/orc":
		return "toggle", "", "", true
	case strings.HasPrefix(lower, "/orchestrator "):
		rest = strings.TrimSpace(trimmed[len("/orchestrator "):])
	case strings.HasPrefix(lower, "/orc "):
		rest = strings.TrimSpace(trimmed[len("/orc "):])
	default:
		return "", "", "", false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "toggle", "", "", true
	}
	switch strings.ToLower(fields[0]) {
	case "on", "enable", "start":
		if len(fields) >= 2 {
			plannerSlot = fields[1]
		}
		if len(fields) >= 3 {
			executorSlot = fields[2]
		}
		return "enable", plannerSlot, executorSlot, true
	case "off", "disable", "stop":
		return "disable", "", "", true
	case "review", "force-review", "force_review":
		return "force_review", "", "", true
	case "status":
		return "status", "", "", true
	default:
		return "toggle", "", "", true
	}
}

// ParseSwarmCommand parses /swarm slash commands into action, argument text, and mode.
func ParseSwarmCommand(prompt string) (action, argText, mode string, ok bool) {
	trimmed := strings.TrimSpace(prompt)
	lower := strings.ToLower(trimmed)
	if lower == "/swarm" {
		return "open", "", "adaptive", true
	}
	if !strings.HasPrefix(lower, "/swarm ") {
		return "", "", "", false
	}
	rest := strings.TrimSpace(trimmed[len("/swarm "):])
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "open", "", "adaptive", true
	}
	first := strings.ToLower(fields[0])
	switch first {
	case "stop", "end":
		return "stop", "", "", true
	case "status":
		return "status", "", "", true
	case "post":
		return "post", strings.TrimSpace(rest[len(fields[0]):]), "", true
	case "mode":
		if len(fields) >= 2 && strings.EqualFold(fields[1], "strict") {
			return "mode", "", "strict", true
		}
		return "mode", "", "adaptive", true
	case "--strict":
		if len(fields) == 1 {
			return "mode", "", "strict", true
		}
	case "--adaptive", "--auto":
		if len(fields) == 1 {
			return "mode", "", "adaptive", true
		}
	}
	mode = "adaptive"
	goalWords := make([]string, 0, len(fields))
	for _, tok := range fields {
		switch strings.ToLower(tok) {
		case "--strict":
			mode = "strict"
		case "--adaptive", "--auto":
			mode = "adaptive"
		default:
			goalWords = append(goalWords, tok)
		}
	}
	return "start", strings.TrimSpace(strings.Join(goalWords, " ")), mode, true
}

// HandleOrchestratorCommand dispatches parsed /orchestrator commands against draft or bound sessions.
func (ctrl *Controller) HandleOrchestratorCommand(blockID, sessionID, action, plannerSlot, executorSlot string, isOrchestratorID string) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	if sessionID == "" {
		switch action {
		case "enable":
			ctrl.host.SetDraftPendingOrchestration(blockID, isOrchestratorID)
		case "disable":
			ctrl.host.SetDraftPendingOrchestration(blockID, "")
		case "status":
			ctrl.host.OpenOrchestrationPicker(blockID)
		default:
			ctrl.host.SetDraftPendingOrchestration(blockID, "toggle:"+isOrchestratorID)
		}
		return
	}
	if plannerSlot == "" {
		plannerSlot = agentproto.ProfileSlotPlanner
	}
	if executorSlot == "" {
		executorSlot = agentproto.ProfileSlotExecutor
	}
	switch action {
	case "enable":
		ctrl.host.TriggerOrchestratorEnable(sessionID, plannerSlot, executorSlot)
		ctrl.host.EnsureOrchestratorSplitOpen(blockID, sessionID)
	case "disable":
		ctrl.host.TriggerOrchestratorDisable(sessionID)
	case "force_review":
		ctrl.host.TriggerOrchestratorForceReview(sessionID)
		ctrl.host.EnsureOrchestratorSplitOpen(blockID, sessionID)
	case "status":
		ctrl.host.EnsureOrchestratorSplitOpen(blockID, sessionID)
	default:
		if ctrl.host.SessionOrchestratorEnabled(sessionID) {
			ctrl.host.TriggerOrchestratorDisable(sessionID)
		} else {
			ctrl.host.TriggerOrchestratorEnable(sessionID, plannerSlot, executorSlot)
			ctrl.host.EnsureOrchestratorSplitOpen(blockID, sessionID)
		}
	}
}

// HandleSwarmCommand dispatches parsed /swarm commands for an active session block.
func (ctrl *Controller) HandleSwarmCommand(blockID, sessionID, action, argText, mode string) {
	if ctrl == nil || ctrl.host == nil || sessionID == "" {
		return
	}
	switch action {
	case "stop":
		ctrl.host.TriggerSwarmStop(sessionID)
	case "mode":
		ctrl.host.TriggerSwarmSetMode(sessionID, mode)
	case "status", "open":
		ctrl.host.EnsureSwarmBoardSplitOpen(blockID, sessionID)
	case "post":
		ctrl.host.TriggerSwarmPost(sessionID, argText)
	case "start":
		if mode == "" {
			mode = "adaptive"
		}
		ctrl.host.StartSwarm(blockID, sessionID, argText, mode)
	}
}

// IsSessionRunning reports whether either local view status or session metadata is running.
func IsSessionRunning(viewStatus, sessStatus string) bool {
	if strings.TrimSpace(viewStatus) != "" {
		return strings.EqualFold(strings.TrimSpace(viewStatus), "running")
	}
	return strings.EqualFold(strings.TrimSpace(sessStatus), "running")
}

// HasCompletedRound reports whether an Orchestrator session already has plan or timeline activity.
func HasCompletedRound(hasItemsOrEvents bool, messageCount int, orc *agentproto.OrchestratorState) bool {
	if orc != nil && strings.TrimSpace(orc.ActivePlan) != "" {
		return true
	}
	if hasItemsOrEvents {
		return true
	}
	return messageCount > 0
}

// SessionStatusLabel returns the compact badge label for an Orchestrator state.
func SessionStatusLabel(tx locales.Messages, viewStatus, sessStatus string, hasItemsOrEvents bool, messageCount int, orc *agentproto.OrchestratorState) string {
	if orc == nil || !orc.Enabled {
		return tx.SchedOrcPhaseInactive()
	}
	if !IsSessionRunning(viewStatus, sessStatus) {
		if HasCompletedRound(hasItemsOrEvents, messageCount, orc) {
			return tx.SchedOrcPhaseFinished()
		}
		return tx.SchedOrcPhaseReady()
	}
	return PhaseLabel(tx, orc)
}

// PhaseLabel formats the active Orchestrator phase badge label.
func PhaseLabel(tx locales.Messages, orc *agentproto.OrchestratorState) string {
	if orc == nil || !orc.Enabled {
		return tx.SchedOrcPhaseInactive()
	}
	switch strings.ToLower(strings.TrimSpace(orc.Phase)) {
	case "execute":
		return tx.SchedOrcPhaseExecute()
	case "plan_review":
		return tx.SchedOrcPhaseReview()
	default:
		return tx.SchedOrcPhasePlan()
	}
}

// SessionStatusSummary returns the full one-line description shown next to the status badge.
func SessionStatusSummary(tx locales.Messages, viewStatus, sessStatus string, hasItemsOrEvents bool, messageCount int, orc *agentproto.OrchestratorState) string {
	if orc == nil || !orc.Enabled {
		return tx.SchedOrcInactiveNotice()
	}
	if !IsSessionRunning(viewStatus, sessStatus) {
		if HasCompletedRound(hasItemsOrEvents, messageCount, orc) {
			return tx.SchedOrcStatusFinishedDesc()
		}
		return tx.SchedOrcStatusReadyDesc()
	}
	return PhaseSummary(tx, orc)
}

// PhaseSummary describes the current Orchestrator relay stage.
func PhaseSummary(tx locales.Messages, orc *agentproto.OrchestratorState) string {
	if orc == nil || !orc.Enabled {
		return tx.SchedOrcInactiveNotice()
	}
	switch strings.ToLower(strings.TrimSpace(orc.Phase)) {
	case "execute":
		return tx.SchedOrcStatusExecuteDescFmt(orc.InvocationsSinceHandoff)
	case "plan_review":
		return tx.SchedOrcStatusReviewDesc()
	default:
		return tx.SchedOrcStatusPlanDesc()
	}
}

// EventKindLabel maps a scheduler event kind identifier to a localized fallback title.
func EventKindLabel(tx locales.Messages, kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "phase_handoff":
		return tx.SchedEventPhaseHandoff()
	case "soft_gate":
		return tx.SchedEventSoftGate()
	case "two_failure_escalation", "scoped_edit_promote", "hot_promote":
		return tx.SchedEventHotPromote()
	case "failover":
		return tx.SchedEventFailover()
	default:
		return tx.SchedOrcCapsuleLabel()
	}
}

// ShortPhaseName returns the localized short label for an Orchestrator phase.
func ShortPhaseName(tx locales.Messages, phase string) string {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "plan":
		return tx.SchedOrcStagePlanShort()
	case "execute":
		return tx.SchedOrcStageExecuteShort()
	case "plan_review":
		return tx.SchedOrcStageReviewShort()
	default:
		return strings.TrimSpace(phase)
	}
}

func phaseStageIndex(phase string) int {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "execute":
		return 1
	case "plan_review":
		return 2
	default:
		return 0
	}
}

func phaseTone(p kit.Palette, phase string) ui.Color {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "execute":
		return p.Success
	case "plan_review":
		return p.Warning
	default:
		return p.Accent
	}
}

// IsSchedulerHandoffPromptPrefix reports whether trimmed starts with an internal scheduler prompt.
func IsSchedulerHandoffPromptPrefix(trimmed string) bool {
	return strings.HasPrefix(trimmed, "Execute the approved plan and verify your changes.") ||
		strings.HasPrefix(trimmed, "Executor handed back for planner review. Reason:") ||
		strings.HasPrefix(trimmed, "[plan review]") ||
		strings.HasPrefix(trimmed, "[plan review due]") ||
		strings.HasPrefix(trimmed, "Review the executor's changes") ||
		strings.HasPrefix(trimmed, "<kong_scheduler_context>") ||
		strings.HasPrefix(trimmed, "<kong_handoff_bundle>") ||
		strings.HasPrefix(trimmed, "Continue working on the active goal (") ||
		strings.HasPrefix(trimmed, "Goal review required (") ||
		strings.HasPrefix(trimmed, "Resume working on the active goal and call goal_complete(")
}

// HumanizeSoftGateNotice replaces raw internal prompt leaks in soft-gate notices with localized copy.
func HumanizeSoftGateNotice(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isInternalPromptLeak(trimmed) ||
		trimmed == locales.In("en").SchedOrcSoftGateBanner() ||
		trimmed == locales.In("zh-Hans").SchedOrcSoftGateBanner() {
		return tx.SchedOrcSoftGateBanner()
	}
	return trimmed
}

func isInternalPromptLeak(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "[plan review due]") ||
		strings.Contains(lower, "reached review cadence") ||
		strings.Contains(lower, "orc_enter_plan_mode") ||
		strings.Contains(lower, "orc_exit_plan_mode") ||
		strings.Contains(lower, "handing back to planner") ||
		lower == "execution review requested"
}

func extractOneLineHeadline(raw string) string {
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#*-0123456789. "))
		if clean != "" {
			return clean
		}
	}
	return ""
}

// ResourceMemoryLabel formats a byte count using binary IEC units.
func ResourceMemoryLabel(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%d B", n)
}

func formatTokenCount(n int64) string {
	if n >= 1_000_000 {
		v := float64(n) / 1_000_000
		if v >= 100 || math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%.0fM", math.Round(v))
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "M"
	}
	if n >= 1_000 {
		v := float64(n) / 1_000
		if v >= 100 || math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%.0fK", math.Round(v))
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "K"
	}
	return strconv.FormatInt(n, 10)
}

// ProviderSwitchEngineLabel maps an engine identifier to its localized composer display label.
func ProviderSwitchEngineLabel(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch agentproto.NormalizeEngine(trimmed) {
	case agentproto.EngineAntigravity:
		return tx.ComposerEngineAntigravity()
	case agentproto.EngineClaude:
		return tx.ComposerEngineClaude()
	case agentproto.EngineOpenCode:
		return tx.ComposerEngineOpenCode()
	case agentproto.EngineGrok:
		return tx.ComposerEngineGrok()
	case agentproto.EnginePi:
		return tx.ComposerEnginePi()
	case agentproto.EngineKimi:
		return tx.ComposerEngineKimi()
	case agentproto.EngineCursor:
		return tx.ComposerEngineCursor()
	default:
		return tx.ComposerEngineCodex()
	}
}

func localizeGoalStatusEventDetail(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "Goal (") {
		return trimmed
	}
	closeIdx := strings.Index(trimmed, "): ")
	if closeIdx < 0 {
		return ""
	}
	metaPart := trimmed[len("Goal ("):closeIdx]
	var budgetParts []string
	for _, seg := range strings.Split(metaPart, "|") {
		part := strings.TrimSpace(seg)
		switch {
		case strings.HasPrefix(part, "Turns: "):
			val := strings.TrimSpace(strings.TrimPrefix(part, "Turns: "))
			if usedStr, maxStr, ok := strings.Cut(val, "/"); ok {
				used, errU := strconv.Atoi(strings.TrimSpace(usedStr))
				maxV, errM := strconv.Atoi(strings.TrimSpace(maxStr))
				if errU == nil && errM == nil && maxV > 0 {
					budgetParts = append(budgetParts, tx.AgentGoalTurnsBudgetFmt(used, maxV))
				}
			}
		case strings.HasPrefix(part, "Tokens: "):
			val := strings.TrimSpace(strings.TrimPrefix(part, "Tokens: "))
			if usedStr, maxStr, ok := strings.Cut(val, "/"); ok {
				used, errU := strconv.ParseInt(strings.TrimSpace(usedStr), 10, 64)
				maxV, errM := strconv.ParseInt(strings.TrimSpace(maxStr), 10, 64)
				if errU == nil && errM == nil && maxV > 0 {
					budgetParts = append(budgetParts, tx.AgentGoalUsageBudgetFmt(
						formatTokenCount(used),
						formatTokenCount(maxV),
					))
				}
			}
		case strings.HasPrefix(part, "Remaining: "):
			if rem := strings.TrimSpace(strings.TrimPrefix(part, "Remaining: ")); rem != "" {
				budgetParts = append(budgetParts, rem)
			}
		}
	}
	return strings.Join(budgetParts, " · ")
}

func localizeGoalPausedEventDetail(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	low := strings.ToLower(trimmed)
	switch {
	case trimmed == "", low == "paused by user", low == "user_paused":
		return ""
	case strings.HasPrefix(trimmed, "Goal ("):
		return localizeGoalStatusEventDetail(tx, trimmed)
	case strings.HasPrefix(low, "turn budget reached ("):
		inner := strings.TrimSuffix(strings.TrimPrefix(low, "turn budget reached ("), ")")
		inner = strings.TrimSpace(strings.TrimSuffix(inner, "turns"))
		if usedStr, maxStr, ok := strings.Cut(inner, "/"); ok {
			used, errU := strconv.Atoi(strings.TrimSpace(usedStr))
			maxV, errM := strconv.Atoi(strings.TrimSpace(maxStr))
			if errU == nil && errM == nil {
				return tx.SchedGoalEventTurnsBudgetReachedFmt(used, maxV)
			}
		}
	case strings.HasPrefix(low, "token budget reached ("):
		inner := strings.TrimSuffix(strings.TrimPrefix(low, "token budget reached ("), ")")
		inner = strings.TrimSpace(strings.TrimSuffix(inner, "tokens"))
		if usedStr, maxStr, ok := strings.Cut(inner, "/"); ok {
			used, errU := strconv.ParseInt(strings.TrimSpace(usedStr), 10, 64)
			maxV, errM := strconv.ParseInt(strings.TrimSpace(maxStr), 10, 64)
			if errU == nil && errM == nil {
				return tx.SchedGoalEventTokensBudgetReachedFmt(
					formatTokenCount(used),
					formatTokenCount(maxV),
				)
			}
		}
	case strings.HasPrefix(low, "time budget deadline reached"):
		return tx.SchedGoalEventTimeBudgetReached()
	}
	return trimmed
}

// ResolveSchedulerEventCopy maps structured scheduler events (EventKind + ReasonCode + counters)
// to localized UI strings while stripping internal LLM prompts and boilerplate.
func ResolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, fallbackTitle, fallbackDetail string) (title, detail string) {
	title = strings.TrimSpace(fallbackTitle)
	detail = strings.TrimSpace(fallbackDetail)
	if meta == nil {
		if isInternalPromptLeak(detail) {
			detail = ""
		}
		return title, detail
	}
	if strings.TrimSpace(meta.Title) != "" {
		title = strings.TrimSpace(meta.Title)
	}
	if strings.TrimSpace(meta.Detail) != "" {
		detail = strings.TrimSpace(meta.Detail)
	}
	if meta.Module == "resource_protection" {
		title = tx.ResourceLimitExceeded()
		switch meta.EventKind {
		case "resource_paused":
			title = tx.ResourceLimitManual()
		case "resource_released":
			title = tx.ResourceLimitReleased()
		}
		if e := meta.ResourceUsage; e != nil {
			var readings []string
			if e.CPUExceeded {
				readings = append(readings, tx.ResourceCPUUsedFmt(fmt.Sprintf("%.1f", e.CPUPercent), fmt.Sprintf("%.1f", e.Limits.CPUPercent)))
			}
			if e.MemoryExceeded {
				readings = append(readings, tx.ResourceMemoryUsedFmt(ResourceMemoryLabel(e.MemoryBytes), ResourceMemoryLabel(e.Limits.MemoryBytes)))
			}
			detail = strings.Join(readings, " · ")
		}
		return title, detail
	}
	if isInternalPromptLeak(detail) {
		detail = ""
	}
	switch strings.ToLower(strings.TrimSpace(meta.ReasonCode)) {
	case "enabled":
		return tx.SchedOrcEventEnabledTitle(), ""
	case "disabled":
		return tx.SchedOrcEventDisabledTitle(), ""
	case "plan_to_execute":
		if strings.Contains(detail, "\n") {
			detail = extractOneLineHeadline(detail)
		}
		return tx.SchedOrcEventPlanToExecTitle(), detail
	case "execute_to_review":
		return tx.SchedOrcEventExecToReviewTitle(), detail
	case "review_cadence":
		return tx.SchedOrcEventCadenceTitle(), detail
	case "manual_review":
		return tx.SchedOrcEventManualReviewTitle(), detail
	case "user_interjection":
		return tx.SchedOrcEventUserFollowUpTitle(), detail
	case "two_failures":
		cnt := meta.FailureCount
		if cnt <= 0 {
			cnt = 2
		}
		return tx.SchedOrcEventTwoFailuresTitleFmt(cnt), detail
	}

	lowerTitle := strings.ToLower(title)
	switch strings.ToLower(strings.TrimSpace(meta.EventKind)) {
	case agentproto.EventKindProviderSwitch:
		fromLabel := ProviderSwitchEngineLabel(tx, meta.FromPhase)
		toLabel := ProviderSwitchEngineLabel(tx, meta.ToPhase)
		swTitle := title
		if fromLabel != "" && toLabel != "" {
			swTitle = tx.AgentProviderSwitchedFromToFmt(fromLabel, toLabel)
		} else if toLabel != "" {
			swTitle = tx.AgentProviderSwitchedFmt(toLabel)
		}
		swDetail := detail
		switch strings.ToLower(strings.TrimSpace(meta.ReasonCode)) {
		case "delta_since_target_last_seen":
			swDetail = tx.AgentProviderSwitchHandoffDelta()
		case "deferred_slash":
			swDetail = tx.AgentProviderSwitchHandoffDeferred()
		case "full_thread_summary", "agent_switch_handoff", "user_switch":
			swDetail = tx.AgentProviderSwitchHandoffFull()
		}
		return swTitle, swDetail
	case "goal_set":
		return tx.SchedGoalEventSetTitle(), localizeGoalStatusEventDetail(tx, detail)
	case "goal_resumed":
		return tx.SchedGoalEventResumedTitle(), localizeGoalStatusEventDetail(tx, detail)
	case "goal_paused":
		pausedTitle := tx.SchedGoalEventPausedTitle()
		if strings.Contains(lowerTitle, "budget") {
			pausedTitle = tx.SchedGoalEventPausedBudgetTitle()
		} else if strings.Contains(lowerTitle, "failed") {
			pausedTitle = tx.SchedGoalEventPausedFailedTitle()
		}
		return pausedTitle, localizeGoalPausedEventDetail(tx, detail)
	case "goal_cleared":
		if strings.EqualFold(detail, "goal removed from session.") || strings.EqualFold(detail, "goal cleared.") {
			detail = ""
		}
		return tx.SchedGoalEventClearedTitle(), detail
	case "goal_completed":
		return tx.SchedGoalEventCompletedTitle(), detail
	case "soft_gate":
		if isInternalPromptLeak(title) || strings.Contains(lowerTitle, "review cadence") {
			title = tx.SchedOrcEventCadenceTitle()
		}
	case "phase_handoff":
		if lowerTitle == "handoff to executor" {
			title = tx.SchedOrcEventPlanToExecTitle()
			if strings.Contains(detail, "\n") {
				detail = extractOneLineHeadline(detail)
			}
		} else if lowerTitle == "handoff to planner" || lowerTitle == "handoff to planner review" {
			title = tx.SchedOrcEventExecToReviewTitle()
		} else if lowerTitle == "goal guard routed to planner review" {
			title = tx.SchedGoalEventReviewRoutedTitle()
			if strings.Contains(strings.ToLower(detail), "goal_complete") {
				detail = tx.SchedGoalEventReviewDetail()
			}
		} else if lowerTitle == "goal guard planner review continuation" {
			title = tx.SchedGoalEventReviewContTitle()
			if strings.Contains(strings.ToLower(detail), "goal_complete") {
				detail = tx.SchedGoalEventReviewDetail()
			}
		}
	case "orchestrator_enabled":
		return tx.SchedOrcEventEnabledTitle(), ""
	case "orchestrator_disabled":
		return tx.SchedOrcEventDisabledTitle(), ""
	}
	return title, detail
}
