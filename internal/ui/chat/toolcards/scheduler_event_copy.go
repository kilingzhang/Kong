package toolcards

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/locales"
)

// ResolveSchedulerEventCopy is what a scheduler event says, in the language of
// the user: by its kind and reason, or as it was stored.
func ResolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, fallbackTitle, fallbackDetail string) (title, detail string) {
	// A stored event title or detail can quote a prompt, a goal objective, or
	// a placeholder session title; each must read as display text.
	title = strings.TrimSpace(citation.PromptDisplayText(fallbackTitle))
	detail = strings.TrimSpace(citation.PromptDisplayText(fallbackDetail))
	if meta == nil {
		return title, detail
	}
	if strings.TrimSpace(meta.Title) != "" {
		title = strings.TrimSpace(citation.PromptDisplayText(meta.Title))
	}
	if strings.TrimSpace(meta.Detail) != "" {
		detail = strings.TrimSpace(citation.PromptDisplayText(meta.Detail))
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
				readings = append(readings, tx.ResourceMemoryUsedFmt(memoryLabel(e.MemoryBytes), memoryLabel(e.Limits.MemoryBytes)))
			}
			detail = strings.Join(readings, " · ")
		}
		return title, detail
	}
	if meta.Module == agentproto.SchedulerModuleBot {
		switch meta.EventKind {
		case agentproto.BotEventNewChat:
			return tx.BotsStartedOver(), ""
		case agentproto.BotEventChatRecreated:
			return tx.BotsChatRecreated(), ""
		}
	}

	lowerTitle := strings.ToLower(title)
	switch strings.ToLower(strings.TrimSpace(meta.EventKind)) {
	case agentproto.EventKindProviderSwitch:
		fromLabel := switchEngineLabel(tx, meta.FromPhase)
		toLabel := switchEngineLabel(tx, meta.ToPhase)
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
		return tx.SchedGoalEventSetTitle(), goalStatusEventDetail(tx, detail)
	case "goal_resumed":
		return tx.SchedGoalEventResumedTitle(), goalStatusEventDetail(tx, detail)
	case "goal_paused":
		pausedTitle := tx.SchedGoalEventPausedTitle()
		if strings.Contains(lowerTitle, "budget") {
			pausedTitle = tx.SchedGoalEventPausedBudgetTitle()
		} else if strings.Contains(lowerTitle, "failed") {
			pausedTitle = tx.SchedGoalEventPausedFailedTitle()
		}
		return pausedTitle, goalPausedEventDetail(tx, detail)
	case "goal_cleared":
		if strings.EqualFold(detail, "goal removed from session.") || strings.EqualFold(detail, "goal cleared.") {
			detail = ""
		}
		return tx.SchedGoalEventClearedTitle(), detail
	case "goal_completed":
		return tx.SchedGoalEventCompletedTitle(), detail
	}
	return title, detail
}

func goalStatusEventDetail(tx locales.Messages, raw string) string {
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
						tokenCountLabel(used),
						tokenCountLabel(maxV),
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

func goalPausedEventDetail(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	low := strings.ToLower(trimmed)
	switch {
	case trimmed == "", low == "paused by user", low == "user_paused":
		return ""
	case trimmed == agentproto.GoalPausedHiveEnded:
		return tx.RoomEndedLine()
	case strings.HasPrefix(trimmed, "Goal ("):
		return goalStatusEventDetail(tx, trimmed)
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
					tokenCountLabel(used),
					tokenCountLabel(maxV),
				)
			}
		}
	case strings.HasPrefix(low, "time budget deadline reached"):
		return tx.SchedGoalEventTimeBudgetReached()
	}
	return trimmed
}

// switchEngineLabel maps an engine identifier to its localized composer display label.
func switchEngineLabel(tx locales.Messages, raw string) string {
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

// memoryLabel formats a byte count using binary IEC units.
func memoryLabel(n uint64) string {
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

func tokenCountLabel(n int64) string {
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
