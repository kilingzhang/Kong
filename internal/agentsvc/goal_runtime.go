//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
)

func (s *Service) startGoalCommand(
	ctx context.Context,
	sessionID string,
	command agentproto.GoalCommand,
	opts agentproto.TurnOptions,
) (agentproto.Session, string, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.Session{}, "", ErrSessionNotFound
	}

	switch command.Type {
	case agentproto.GoalCommandShow:
		if _, err := s.GetThreadGoal(ctx, sessionID); err != nil {
			return sess, "", err
		}
		return sess, "", nil
	case agentproto.GoalCommandClear:
		return sess, "", s.ClearThreadGoal(ctx, sessionID)
	case agentproto.GoalCommandPause:
		current, err := s.GetThreadGoal(ctx, sessionID)
		if err != nil {
			return sess, "", err
		}
		if current == nil {
			return sess, "", agentproto.ErrNoGoal
		}
		if _, err := s.SetThreadGoal(ctx, agentproto.ThreadGoalSetOptions{
			SessionID: sessionID,
			Status:    "paused",
		}); err != nil {
			return sess, "", err
		}
		return sess, "", nil
	case agentproto.GoalCommandResume:
		current, err := s.GetThreadGoal(ctx, sessionID)
		if err != nil {
			return sess, "", err
		}
		if current == nil {
			return sess, "", agentproto.ErrNoGoal
		}
		opts.FallbackTitleSeed = current.Objective
		updated, turnID, err := s.startTurnWithOptionsRaw(
			ctx,
			sessionID,
			agentproto.GoalStartPrompt(current.Objective),
			opts,
		)
		if err != nil {
			return updated, "", err
		}
		if _, err := s.SetThreadGoal(ctx, agentproto.ThreadGoalSetOptions{
			SessionID: sessionID,
			Status:    "active",
		}); err != nil {
			return updated, turnID, err
		}
		return updated, turnID, nil
	case agentproto.GoalCommandSet:
		if err := agentproto.ValidateGoalObjective(command.Objective); err != nil {
			return sess, "", err
		}
		current, err := s.GetThreadGoal(ctx, sessionID)
		if err != nil {
			return sess, "", err
		}
		if current != nil {
			if err := s.clearThreadGoal(ctx, sessionID, false); err != nil {
				return sess, "", err
			}
		}
		if _, err := s.setThreadGoal(ctx, agentproto.ThreadGoalSetOptions{
			SessionID: sessionID,
			Objective: command.Objective,
			Status:    "paused",
		}, false); err != nil {
			s.emitStoredGoalUpdate(sessionID)
			return sess, "", err
		}
		opts.FallbackTitleSeed = command.Objective
		updated, turnID, err := s.startTurnWithOptionsRaw(
			ctx,
			sessionID,
			agentproto.GoalStartPrompt(command.Objective),
			opts,
		)
		if err != nil {
			s.emitStoredGoalUpdate(sessionID)
			return updated, "", err
		}
		if _, err := s.SetThreadGoal(ctx, agentproto.ThreadGoalSetOptions{
			SessionID: sessionID,
			Status:    "active",
		}); err != nil {
			s.emitStoredGoalUpdate(sessionID)
			return updated, turnID, err
		}
		return updated, turnID, nil
	default:
		return sess, "", errors.New("unsupported goal command")
	}
}
