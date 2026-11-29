//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

// GetThreadGoal reads and persists the current GoalState for sess.
func (d *Driver) GetThreadGoal(ctx context.Context, sess agentproto.Session) (*agentproto.GoalState, error) {
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || d.svc == nil || d.svc.HasRegisteredSlashHandlers() {
		return agentsvc.CloneGoalState(sess.Schedulers.Goal), nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := proc.Client.Thread.GoalGet(rpcCtx, protocol.ThreadGoalGetParams{ThreadID: threadID})
	if err != nil {
		return nil, err
	}
	goal := convertProtocolGoal(resp.Goal)
	d.svc.ApplyGoalUpdate(sess.ID, threadID, goal, false)
	return agentsvc.CloneGoalState(goal), nil
}

// SetThreadGoal creates or updates a session's GoalState and syncs Thread.GoalSet on Codex.
func (d *Driver) SetThreadGoal(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ThreadGoalSetOptions) (*agentproto.GoalState, string, error) {
	if d.svc == nil || d.svc.HasRegisteredSlashHandlers() {
		nowMs := time.Now().UnixMilli()
		next := agentsvc.CloneGoalState(sess.Schedulers.Goal)
		if next == nil {
			next = &agentproto.GoalState{CreatedAt: nowMs}
		}
		if obj := strings.TrimSpace(opts.Objective); obj != "" {
			next.Objective = obj
		}
		if st := strings.TrimSpace(opts.Status); st != "" {
			next.Status = st
		} else if next.Status == "" {
			next.Status = "active"
		}
		if opts.MaxTurns > 0 {
			next.MaxTurns = opts.MaxTurns
		}
		if opts.DeadlineUnix > 0 {
			next.DeadlineUnix = opts.DeadlineUnix
		}
		if opts.ClearBudget {
			next.MaxTokens = 0
		} else if opts.TokenBudget != nil {
			next.MaxTokens = *opts.TokenBudget
		}
		next.UpdatedAt = nowMs
		return agentsvc.CloneGoalState(next), sess.ActiveNativeThreadID(), nil
	}

	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	threadID, _, _, err := d.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, agentproto.NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return nil, "", err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		_, _, _ = d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, 0)
			return true
		})
	}

	origin := protocol.ThreadGoalMutationOriginUser
	params := protocol.ThreadGoalSetParams{
		ThreadID: threadID,
		Origin:   &origin,
	}
	if obj := strings.TrimSpace(opts.Objective); obj != "" {
		params.Objective = protocol.Ptr(obj)
	}
	if st := strings.TrimSpace(opts.Status); st != "" {
		gs := protocol.ThreadGoalStatus(st)
		params.Status = &gs
	}
	if opts.ClearBudget {
		params.TokenBudget = protocol.OptionalNullable[int64]{Present: true, Value: nil}
	} else if opts.TokenBudget != nil {
		v := *opts.TokenBudget
		params.TokenBudget = protocol.OptionalNullable[int64]{Present: true, Value: &v}
	}
	resp, err := proc.Client.Thread.GoalSet(rpcCtx, params)
	if err != nil {
		return nil, "", err
	}
	goal := convertProtocolGoal(&resp.Goal)
	if goal != nil {
		if opts.MaxTurns > 0 {
			goal.MaxTurns = opts.MaxTurns
		}
		if opts.DeadlineUnix > 0 {
			goal.DeadlineUnix = opts.DeadlineUnix
		}
	}
	return agentsvc.CloneGoalState(goal), threadID, nil
}

// ClearThreadGoal clears the upstream goal on Codex app-server.
func (d *Driver) ClearThreadGoal(ctx context.Context, sess agentproto.Session) error {
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || d.svc == nil || d.svc.HasRegisteredSlashHandlers() {
		return nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	origin := protocol.ThreadGoalMutationOriginUser
	_, err = proc.Client.Thread.GoalClear(rpcCtx, protocol.ThreadGoalClearParams{
		ThreadID: threadID,
		Origin:   &origin,
	})
	return err
}

// InjectCompactionItems appends raw Responses API items onto an existing thread ID.
func (d *Driver) InjectCompactionItems(ctx context.Context, threadID string, items []json.RawMessage) error {
	cleanID := strings.TrimSpace(threadID)
	if cleanID == "" || len(items) == 0 {
		return nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	_, err = proc.Client.Thread.InjectItems(ctx, protocol.ThreadInjectItemsParams{
		ThreadID: cleanID,
		Items:    items,
	})
	return err
}

// InjectThreadItems appends raw Responses API items onto sess's thread (starting/resuming if needed).
func (d *Driver) InjectThreadItems(ctx context.Context, sess agentproto.Session, proj agentproto.Project, items []json.RawMessage) (string, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	threadID, _, _, err := d.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, agentproto.NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return "", err
	}
	if _, err := proc.Client.Thread.InjectItems(rpcCtx, protocol.ThreadInjectItemsParams{
		ThreadID: threadID,
		Items:    items,
	}); err != nil {
		return "", err
	}
	if d.svc != nil {
		d.svc.RetainInjectedContextItems(sess.ID, items)
	}
	return threadID, nil
}

// StartReview launches a native Codex inline code review turn.
func (d *Driver) StartReview(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ReviewStartOptions) (agentproto.Session, string, error) {
	if _, err := os.Stat(proj.RootPath); err != nil {
		return agentproto.Session{}, "", fmt.Errorf("project directory unavailable: %w", err)
	}
	target, err := buildReviewTarget(opts)
	if err != nil {
		return agentproto.Session{}, "", err
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.Session{}, "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	threadID, resolvedModel, resolvedEffort, err := d.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, agentproto.NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return agentproto.Session{}, "", err
	}
	doStart := func() (string, error) {
		resp, err := proc.Client.Review.Start(rpcCtx, protocol.ReviewStartParams{
			ThreadID: threadID,
			Target:   target,
			Delivery: protocol.Ptr(protocol.ReviewDeliveryInline),
		})
		if err != nil {
			return "", err
		}
		return resp.Turn.ID, nil
	}
	if d.svc == nil {
		tid, sErr := doStart()
		return sess, tid, sErr
	}
	return d.svc.RunInlineReviewStart(sess.ID, threadID, resolvedModel, resolvedEffort, doStart)
}

func buildReviewTarget(opts agentproto.ReviewStartOptions) (protocol.ReviewTargetWrapper, error) {
	switch strings.TrimSpace(opts.TargetKind) {
	case "", "uncommittedChanges":
		return protocol.ReviewTargetWrapper{Value: &protocol.UncommittedChangesReviewTarget{}}, nil
	case "baseBranch":
		br := strings.TrimSpace(opts.Branch)
		if br == "" {
			return protocol.ReviewTargetWrapper{}, errors.New("branch is required for baseBranch review target")
		}
		return protocol.ReviewTargetWrapper{Value: &protocol.BaseBranchReviewTarget{Branch: br}}, nil
	case "commit":
		sha := strings.TrimSpace(opts.CommitSHA)
		if sha == "" {
			return protocol.ReviewTargetWrapper{}, errors.New("commit_sha is required for commit review target")
		}
		var titlePtr *string
		if t := strings.TrimSpace(opts.CommitTitle); t != "" {
			titlePtr = &t
		}
		return protocol.ReviewTargetWrapper{Value: &protocol.CommitReviewTarget{SHA: sha, Title: titlePtr}}, nil
	case "custom":
		instr := strings.TrimSpace(opts.Instructions)
		if instr == "" {
			return protocol.ReviewTargetWrapper{}, errors.New("instructions are required for custom review target")
		}
		return protocol.ReviewTargetWrapper{Value: &protocol.CustomReviewTarget{Instructions: instr}}, nil
	default:
		return protocol.ReviewTargetWrapper{}, fmt.Errorf("unsupported review target %q", opts.TargetKind)
	}
}

func convertProtocolGoal(g *protocol.ThreadGoal) *agentproto.GoalState {
	if g == nil {
		return nil
	}
	var maxTokens int64
	if g.TokenBudget != nil && *g.TokenBudget > 0 {
		maxTokens = *g.TokenBudget
	}
	return &agentproto.GoalState{
		Objective:       g.Objective,
		Status:          string(g.Status),
		MaxTokens:       maxTokens,
		UsedTokens:      g.TokensUsed,
		TimeUsedSeconds: g.TimeUsedSeconds,
		CreatedAt:       agentsvc.UnixSecOrMsToMs(g.CreatedAt),
		UpdatedAt:       agentsvc.UnixSecOrMsToMs(g.UpdatedAt),
	}
}
