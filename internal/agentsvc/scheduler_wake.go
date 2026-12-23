//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

// WakeSession starts or enqueues a continuation turn on sessionID with optional profile override and handoff context.
func (s *Service) WakeSession(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) error {
	_, err := s.wakeSessionDetailed(ctx, sessionID, prompt, override, handoff)
	return err
}

func (s *Service) wakeSessionDetailed(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) (string, error) {
	if err := s.checkSessionCreationPolicy(sessionID); err != nil {
		return "", err
	}
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return "", ErrSessionNotFound
	}
	if sess.Schedulers.Goal != nil && sess.Schedulers.Goal.ResumeOnWake {
		if updatedGoal, gSnap, uErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
			if st.Schedulers.Goal == nil {
				return
			}
			if agentproto.NormalizeThreadGoalStatus(st.Schedulers.Goal.Status) == "paused" {
				st.Schedulers.Goal.Status = "active"
			}
			st.Schedulers.Goal.ResumeOnWake = false
			st.Schedulers.Goal.UpdatedAt = time.Now().Unix()
		}); uErr == nil {
			sess = updatedGoal
			s.notifyIndexChanged(s.withPendingCounts(gSnap))
			s.NotifyToolsChanged(sessionID)
			s.EmitGoalState(sessionID, updatedGoal.Schedulers.Goal)
		}
	}
	if sess.ResourcePaused() {
		return "", agentproto.ErrResourcePaused
	}
	// As before a person's turn: a worktree Kong released when it last
	// stopped comes back from its branch.
	if strings.TrimSpace(sess.WorktreePath) != "" {
		if _, err := s.RestoreMissingWorktree(ctx, sessionID); err != nil {
			return "", err
		}
	}
	// Detach woken turn lifetime from transient caller contexts (e.g. HTTP /mcp tool requests)
	// and bind it to the Service lifecycle instead.
	wakeCtx := s.serviceRunCtx()
	opts := agentproto.TurnOptions{
		IsSchedulerTurn: true,
		Translation:     agentproto.TranslationSkip,
	}
	if override != nil {
		cp := override.Clone()
		opts.ProfileOverride = &cp
	}
	if handoff != nil {
		hb := *handoff
		hb.RecentCommands = slices.Clone(handoff.RecentCommands)
		hb.TouchedFiles = slices.Clone(handoff.TouchedFiles)
		hb.UserQueuedDelta = slices.Clone(handoff.UserQueuedDelta)
		opts.Handoff = &hb
	}
	if s.isSessionBusyForQueue(sessionID, sess) {
		return s.enqueueSchedulerWakeTurnDetailed(sessionID, prompt, opts)
	}
	_, _, err := s.StartTurnWithOptions(wakeCtx, sessionID, prompt, opts)
	return "", err
}
