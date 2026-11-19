//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
)

func (s *Service) startGoalCommand(
	ctx context.Context,
	sessionID string,
	command GoalCommand,
	opts TurnOptions,
) (Session, string, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return Session{}, "", ErrSessionNotFound
	}

	switch command.Type {
	case GoalCommandShow:
		if _, err := s.GetThreadGoal(ctx, sessionID); err != nil {
			return sess, "", err
		}
		return sess, "", nil
	case GoalCommandClear:
		return sess, "", s.ClearThreadGoal(ctx, sessionID)
	case GoalCommandPause:
		current, err := s.GetThreadGoal(ctx, sessionID)
		if err != nil {
			return sess, "", err
		}
		if current == nil {
			return sess, "", ErrNoGoal
		}
		if _, err := s.SetThreadGoal(ctx, ThreadGoalSetOptions{
			SessionID: sessionID,
			Status:    "paused",
		}); err != nil {
			return sess, "", err
		}
		return sess, "", nil
	case GoalCommandResume:
		current, err := s.GetThreadGoal(ctx, sessionID)
		if err != nil {
			return sess, "", err
		}
		if current == nil {
			return sess, "", ErrNoGoal
		}
		opts.titleSeed = current.Objective
		updated, turnID, err := s.startTurnWithOptionsRaw(
			ctx,
			sessionID,
			goalStartPrompt(current.Objective),
			opts,
		)
		if err != nil {
			return updated, "", err
		}
		if _, err := s.SetThreadGoal(ctx, ThreadGoalSetOptions{
			SessionID: sessionID,
			Status:    "active",
		}); err != nil {
			return updated, turnID, err
		}
		return updated, turnID, nil
	case GoalCommandSet:
		if err := validateGoalObjective(command.Objective); err != nil {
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
		if _, err := s.setThreadGoal(ctx, ThreadGoalSetOptions{
			SessionID: sessionID,
			Objective: command.Objective,
			Status:    "paused",
		}, false); err != nil {
			s.emitStoredGoalUpdate(sessionID)
			return sess, "", err
		}
		opts.titleSeed = command.Objective
		updated, turnID, err := s.startTurnWithOptionsRaw(
			ctx,
			sessionID,
			goalStartPrompt(command.Objective),
			opts,
		)
		if err != nil {
			s.emitStoredGoalUpdate(sessionID)
			return updated, "", err
		}
		if _, err := s.SetThreadGoal(ctx, ThreadGoalSetOptions{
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
