//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"strings"
)

const maxMissingReplyAutoContinues = 3

const missingReplyContinuePrompt = schedulerContextOpenTag + "\n" +
	"[auto-continue] Your previous turn completed without returning a final assistant response (for example, output was placed only in reasoning/thinking or stopped right after tools). Continue and complete the task directly without asking for confirmation, and write your final response in the assistant message.\n" +
	schedulerContextCloseTag

// NeedsPostTurnSettlement reports whether post-turn settlement should hold the
// session running across HookChain continuation or missing-reply auto-continue.
func (s *Service) NeedsPostTurnSettlement(sess *agentproto.Session, outcome TurnOutcome, willDrainQueue bool) bool {
	if s == nil || sess == nil {
		return false
	}
	if s.HookChain() != nil && (!allSchedulersNil(sess) || outcome.IsRateLimited || outcome.IsTransientFault) {
		return true
	}
	return s.canAutoContinueMissingReply(sess, outcome, willDrainQueue)
}

func (s *Service) resetMissingReplyContinues(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.sched.schedMu.Lock()
	delete(s.sched.missingReplyContinuesBySess, sessionID)
	s.sched.schedMu.Unlock()
}

func (s *Service) canAutoContinueMissingReply(sess *agentproto.Session, outcome TurnOutcome, willDrainQueue bool) bool {
	if s == nil || s.closed.Load() || sess == nil || sess.ID == "" {
		return false
	}
	if willDrainQueue || s.hasQueuedTurns(sess.ID) {
		return false
	}
	if !isEligibleMissingReplyOutcome(sess, outcome) {
		return false
	}
	s.sched.schedMu.Lock()
	attempts := s.sched.missingReplyContinuesBySess[sess.ID]
	s.sched.schedMu.Unlock()
	return attempts < maxMissingReplyAutoContinues
}

func (s *Service) claimMissingReplyContinue(sessionID string, expectedEpoch uint64) (nextEpoch uint64, attempt int, ok bool) {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if s.sched.turnActiveBySess == nil {
		s.sched.turnActiveBySess = make(map[string]bool)
	}
	if s.sched.turnEpochBySess == nil {
		s.sched.turnEpochBySess = make(map[string]uint64)
	}
	if s.sched.missingReplyContinuesBySess == nil {
		s.sched.missingReplyContinuesBySess = make(map[string]int)
	}
	if s.sched.turnActiveBySess[sessionID] || s.sched.turnEpochBySess[sessionID] != expectedEpoch {
		return 0, 0, false
	}
	attempts := s.sched.missingReplyContinuesBySess[sessionID]
	if attempts >= maxMissingReplyAutoContinues {
		return 0, 0, false
	}
	attempts++
	s.sched.missingReplyContinuesBySess[sessionID] = attempts
	s.sched.turnEpochBySess[sessionID]++
	s.sched.turnActiveBySess[sessionID] = true
	return s.sched.turnEpochBySess[sessionID], attempts, true
}

func (s *Service) tryRunMissingReplyContinue(
	ctx context.Context,
	sess agentproto.Session,
	settledEpoch uint64,
	outcome TurnOutcome,
	willDrainQueue bool,
) bool {
	if s == nil || s.closed.Load() || ctx.Err() != nil || sess.ID == "" {
		return false
	}
	if willDrainQueue || s.hasQueuedTurns(sess.ID) {
		return false
	}
	if !isEligibleMissingReplyOutcome(&sess, outcome) {
		return false
	}
	nextEpoch, attempt, reserved := s.claimMissingReplyContinue(sess.ID, settledEpoch)
	if !reserved {
		return false
	}
	s.diagEvent("agent", "scheduler.missing_reply_continue", map[string]any{
		"session_id": sess.ID,
		"turn_id":    outcome.TurnID,
		"attempt":    attempt,
		"max":        maxMissingReplyAutoContinues,
	})
	nextOpts := agentproto.TurnOptions{
		RuntimeMode:     sess.RuntimeMode,
		IsSchedulerTurn: true,
	}
	if _, _, startErr := s.executeScheduledOrDirectTurnWithEpoch(ctx, sess.ID, missingReplyContinuePrompt, nextOpts, nextEpoch); startErr != nil {
		s.clearTurnCycleStartedAt(sess.ID)
		s.diagEvent("agent", "scheduler.missing_reply_continue_failed", map[string]any{
			"session_id": sess.ID,
			"attempt":    attempt,
			"error":      startErr.Error(),
		})
		s.releaseHeldTurnCompletion(sess.ID, settledEpoch, true, "error", startErr.Error())
		s.triggerSessionWakeOnDone(sess.ID, "failed", startErr.Error())
	}
	return true
}

func isEligibleMissingReplyOutcome(sess *agentproto.Session, outcome TurnOutcome) bool {
	if sess == nil || sess.ID == "" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(outcome.Status), "completed") {
		return false
	}
	if outcome.SkipMissingReplyContinue || sess.IsSubagent() || sess.IsHiddenChild() || sess.ResourcePaused() {
		return false
	}
	if outcome.ControlSignal != "" || outcome.GoalCompleted || outcome.DelegatedWakePending || outcome.SwarmHasPending {
		return false
	}
	if !turnHasTraceActivity(outcome.TurnItems) {
		return false
	}
	return !turnHasUserVisibleReply(outcome)
}

func turnHasTraceActivity(items []agentproto.TurnItem) bool {
	for _, it := range items {
		if it.Kind == "" || it.Kind == "user" || it.Kind == "compaction" {
			continue
		}
		if turnItemHasVisibleTraceBody(it) {
			return true
		}
	}
	return false
}

func turnHasUserVisibleReply(outcome TurnOutcome) bool {
	if strings.TrimSpace(outcome.AssistantItemText) != "" {
		return true
	}
	if strings.TrimSpace(agentproto.FinalAssistantReply(outcome.TurnItems)) != "" {
		return true
	}
	for _, it := range outcome.TurnItems {
		if agentproto.IsRestrictedAnswer(it) {
			return true
		}
		switch it.Kind {
		case "plan":
			if it.Source == "proposed" && strings.TrimSpace(it.Text) != "" {
				return true
			}
		case "image_gen":
			if len(it.Media) > 0 || strings.TrimSpace(it.Output) != "" {
				return true
			}
		case "review_exited":
			if turnItemHasVisibleTraceBody(it) {
				return true
			}
		case "command":
			if it.Source == "user_shell" || it.Source == "userShell" {
				return true
			}
		}
	}
	// Mirror promoteTrailingCommentaryReplies in internal/ui/chat/trace_segments.go:
	// when a turn ends with a non-empty commentary message (skipping trailing
	// compaction markers), the UI promotes that commentary to the visible reply.
	for i := len(outcome.TurnItems) - 1; i >= 0; i-- {
		it := outcome.TurnItems[i]
		if !turnItemHasVisibleTraceBody(it) || it.Kind == "compaction" {
			continue
		}
		if (it.Kind == "commentary" || (it.Kind == "assistant" && it.Phase == "commentary")) &&
			strings.TrimSpace(it.Text) != "" {
			return true
		}
		break
	}
	if len(outcome.TurnItems) == 0 && strings.TrimSpace(outcome.AssistantText) != "" {
		return true
	}
	return false
}

func turnItemHasVisibleTraceBody(it agentproto.TurnItem) bool {
	switch it.Kind {
	case "thought":
		return strings.TrimSpace(it.ThoughtSummary) != "" || strings.TrimSpace(it.ThoughtText) != ""
	case "commentary", "assistant", "plan":
		return strings.TrimSpace(it.Text) != ""
	case "scheduler_event":
		return it.SchedulerEvent != nil
	case agentproto.TurnItemKindSessionProposal:
		return it.SessionProposal != nil
	case agentproto.TurnItemKindAnsweredInput:
		return it.AnsweredInput != nil && len(it.AnsweredInput.Questions) > 0
	case "compaction", "command", "file_change", "mcp_tool", "web_search", "image_view", "collab", "subagent",
		"review_entered", "review_exited", "image_gen", "hook_prompt", "hook", "sleep", "tool_output", "unknown_item":
		return true
	default:
		return false
	}
}
