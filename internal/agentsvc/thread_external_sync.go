//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

func threadIDFilterSet(threadIDs []string) (map[string]bool, bool) {
	if threadIDs == nil {
		return nil, false
	}
	out := make(map[string]bool, len(threadIDs))
	for _, raw := range threadIDs {
		if tid := strings.TrimSpace(raw); tid != "" {
			out[tid] = true
		}
	}
	return out, true
}

func sortExternalThreadCandidates(candidates []ExternalThreadCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].UpdatedAtMs != candidates[j].UpdatedAtMs {
			return candidates[i].UpdatedAtMs > candidates[j].UpdatedAtMs
		}
		if candidates[i].CreatedAtMs != candidates[j].CreatedAtMs {
			return candidates[i].CreatedAtMs > candidates[j].CreatedAtMs
		}
		return candidates[i].ThreadID < candidates[j].ThreadID
	})
}

func externalTargetProjectsByPath(snap IndexSnapshot, projectID string) (map[string]Project, []Project, error) {
	projByPath := make(map[string]Project, len(snap.Projects)*2)
	var targetProjects []Project
	for _, p := range snap.Projects {
		if projectID != "" && p.ID != projectID {
			continue
		}
		if key := canonicalPathKey(p.RootPath); key != "" {
			projByPath[key] = p
		}
		if clean := filepath.Clean(strings.TrimSpace(p.RootPath)); clean != "" && clean != "." {
			if eval, eErr := filepath.EvalSymlinks(clean); eErr == nil {
				if key := canonicalPathKey(eval); key != "" {
					projByPath[key] = p
				}
			}
		}
		targetProjects = append(targetProjects, p)
	}
	if projectID != "" && len(targetProjects) == 0 {
		return nil, nil, ErrProjectNotFound
	}
	return projByPath, targetProjects, nil
}

func lookupExternalProjectByCwd(projByPath map[string]Project, rawCwd string) (Project, bool) {
	clean := filepath.Clean(strings.TrimSpace(rawCwd))
	if key := canonicalPathKey(clean); key != "" {
		if p, ok := projByPath[key]; ok {
			return p, true
		}
	}
	if clean != "" && clean != "." {
		if eval, eErr := filepath.EvalSymlinks(clean); eErr == nil {
			if key := canonicalPathKey(eval); key != "" {
				if p, ok := projByPath[key]; ok {
					return p, true
				}
			}
		}
	}
	return Project{}, false
}

func fetchCodexThreadScopes(fetch func(*string, bool) error, targetCwd string, includeArchived bool, shouldFallback func() bool) error {
	run := func(cwd *string) error {
		if err := fetch(cwd, false); err != nil {
			return err
		}
		if includeArchived {
			if err := fetch(cwd, true); err != nil {
				return err
			}
		}
		return nil
	}
	if targetCwd == "" {
		return run(nil)
	}
	if err := run(&targetCwd); err != nil {
		return err
	}
	// Codex upstream cwd filter on Windows can be case-sensitive; fall back to an unfiltered list once if empty.
	if runtime.GOOS == "windows" && shouldFallback != nil && shouldFallback() {
		return run(nil)
	}
	return nil
}

// ListExternalThreads lists upstream Codex threads matching tracked project workspaces without importing them.
func (s *Service) ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]ExternalThreadCandidate, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	snap := s.store.Snapshot()
	projByPath, targetProjects, err := externalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return nil, err
	}
	existing := existingNativeThreadSet(snap, EngineCodex)
	seen := make(map[string]int)
	var out []ExternalThreadCandidate

	fetchScope := func(cwd *string, archived bool) error {
		var cursor *string
		for page := 0; page < 20; page++ {
			params := protocol.ThreadListParams{
				Cursor:   cursor,
				Limit:    protocol.Ptr(uint32(50)),
				Archived: protocol.Ptr(archived),
			}
			if cwd != nil {
				params.Cwd = cwd
			}
			resp, err := proc.Client.Thread.List(rpcCtx, params)
			if err != nil {
				return err
			}
			for _, th := range resp.Data {
				if extractParentThreadFromThread(th) != "" || isSubagentThreadSource(th) {
					continue
				}
				if _, matched := lookupExternalProjectByCwd(projByPath, th.Cwd); !matched {
					continue
				}
				tid := strings.TrimSpace(th.ID)
				if tid == "" {
					continue
				}
				name := strings.TrimSpace(derefString(th.Name))
				cand := ExternalThreadCandidate{
					ThreadID:        tid,
					Title:           firstNonEmptyString(name, th.Preview),
					Preview:         strings.TrimSpace(th.Preview),
					Model:           strings.TrimSpace(derefString(th.Model)),
					CreatedAtMs:     unixSecOrMsToMs(th.CreatedAt),
					UpdatedAtMs:     unixSecOrMsToMs(th.UpdatedAt),
					Archived:        archived,
					AlreadyImported: existing[tid],
				}
				if idx, dup := seen[tid]; dup {
					if out[idx].Archived && !cand.Archived {
						out[idx] = cand
					}
					continue
				}
				seen[tid] = len(out)
				out = append(out, cand)
			}
			if resp.NextCursor == nil || *resp.NextCursor == "" {
				break
			}
			cursor = resp.NextCursor
		}
		return nil
	}

	targetCwd := ""
	if projectID != "" {
		targetCwd = targetProjects[0].RootPath
	}
	if err := fetchCodexThreadScopes(fetchScope, targetCwd, includeArchived, func() bool { return len(out) == 0 }); err != nil {
		return nil, err
	}

	sortExternalThreadCandidates(out)
	return out, nil
}

// SyncExternalThreads fetches upstream Codex threads and imports any matching tracked project workspaces.
func (s *Service) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool) (int, IndexSnapshot, error) {
	return s.SyncExternalThreadsSelected(ctx, projectID, includeArchived, nil)
}

// SyncExternalThreadsSelected imports upstream Codex threads matching tracked project workspaces,
// optionally restricted to threadIDs when threadIDs is non-nil.
func (s *Service) SyncExternalThreadsSelected(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, IndexSnapshot, error) {
	snap := s.store.Snapshot()
	projByPath, targetProjects, err := externalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return 0, IndexSnapshot{}, err
	}
	filterSet, filtered := threadIDFilterSet(threadIDs)
	if filtered && len(filterSet) == 0 {
		return 0, s.Index(), nil
	}

	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return 0, IndexSnapshot{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	imported := 0
	fetchScope := func(cwd *string, archived bool) error {
		var cursor *string
		for page := 0; page < 20; page++ {
			params := protocol.ThreadListParams{
				Cursor:   cursor,
				Limit:    protocol.Ptr(uint32(50)),
				Archived: protocol.Ptr(archived),
			}
			if cwd != nil {
				params.Cwd = cwd
			}
			resp, err := proc.Client.Thread.List(rpcCtx, params)
			if err != nil {
				return err
			}
			var parents []protocol.Thread
			var subagents []protocol.Thread
			for _, th := range resp.Data {
				if extractParentThreadFromThread(th) != "" || isSubagentThreadSource(th) {
					subagents = append(subagents, th)
				} else {
					parents = append(parents, th)
				}
			}
			for _, th := range parents {
				if filtered && !filterSet[strings.TrimSpace(th.ID)] {
					continue
				}
				proj, matched := lookupExternalProjectByCwd(projByPath, th.Cwd)
				if !matched {
					continue
				}
				name := strings.TrimSpace(derefString(th.Name))
				rec := ThreadImportRecord{
					ThreadID:    th.ID,
					Title:       firstNonEmptyString(name, th.Preview),
					TitleAuto:   name == "",
					Model:       derefString(th.Model),
					CreatedAtMs: unixSecOrMsToMs(th.CreatedAt),
					UpdatedAtMs: unixSecOrMsToMs(th.UpdatedAt),
					Archived:    archived,
					Status:      threadStatusToSessionStatus(th.Status.Value),
				}
				if th.ForkedFromID != nil {
					rec.ForkedFromID = *th.ForkedFromID
				}
				if th.ReasoningEffort != nil {
					rec.ReasoningEffort = string(*th.ReasoningEffort)
				}
				if _, changed, iErr := s.store.ImportExternalThread(proj.ID, rec); iErr == nil && changed {
					imported++
				}
			}
			for _, th := range subagents {
				parentThreadID := extractParentThreadFromThread(th)
				if parentThreadID == "" {
					continue
				}
				if filtered && !filterSet[parentThreadID] {
					continue
				}
				parentSess, _, ok := s.store.FindSessionByThreadIDAny(parentThreadID)
				if !ok {
					// Never import orphan subagent threads as top-level sidebar sessions.
					continue
				}
				s.registerChildThread(parentThreadID, th.ID)
				if archived {
					continue
				}
				agentPath, role, nickname := extractSubagentMetaFromThread(th)
				name := strings.TrimSpace(derefString(th.Name))
				title := firstNonEmptyString(name, FormatSubagentDisplayTitle(agentPath, firstNonEmptyString(role, nickname), th.Preview, th.ID))
				status := subagentStatusFromThreadStatus(th.Status.Value)
				opts := UpsertSubagentSessionOptions{
					ParentSessionID: parentSess.ID,
					ParentThreadID:  parentThreadID,
					ThreadID:        th.ID,
					SubagentID:      "codex:" + th.ID,
					AgentPath:       agentPath,
					Role:            firstNonEmptyString(role, nickname),
					Title:           title,
					Origin:          SubagentOriginProviderNative,
					Status:          status,
					Model:           derefString(th.Model),
					StartedAtMs:     unixSecOrMsToMs(th.CreatedAt),
				}
				if th.ReasoningEffort != nil {
					opts.ReasoningEffort = string(*th.ReasoningEffort)
				}
				if IsSubagentSettledStatus(status) {
					opts.CompletedAtMs = unixSecOrMsToMs(th.UpdatedAt)
				}
				if _, _, changed, uErr := s.store.UpsertSubagentSession(opts); uErr == nil && changed {
					imported++
				}
			}
			if resp.NextCursor == nil || *resp.NextCursor == "" {
				break
			}
			cursor = resp.NextCursor
		}
		return nil
	}

	targetCwd := ""
	if projectID != "" {
		targetCwd = targetProjects[0].RootPath
	}
	if err := fetchCodexThreadScopes(fetchScope, targetCwd, includeArchived, func() bool { return imported == 0 }); err != nil {
		return imported, s.Index(), err
	}

	latest := s.Index()
	if imported > 0 {
		s.notifyIndexChanged(latest)
	}
	return imported, latest, nil
}

// ListThreads calls protocol Thread.List directly.
func (s *Service) ListThreads(ctx context.Context, params protocol.ThreadListParams) (protocol.ThreadListResponse, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return protocol.ThreadListResponse{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return proc.Client.Thread.List(rpcCtx, params)
}

// ListThreadsJSON calls protocol Thread.ListJSON directly with full filter semantics.
func (s *Service) ListThreadsJSON(ctx context.Context, params protocol.ThreadListParamsJSON) (protocol.ThreadListResponse, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return protocol.ThreadListResponse{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return proc.Client.Thread.ListJSON(rpcCtx, params)
}

// GetThreadGoal reads and persists the current GoalState for sessionID.
func (s *Service) GetThreadGoal(ctx context.Context, sessionID string) (*GoalState, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || sess.EffectiveEngine() != EngineCodex || s.hasRegisteredSlashHandlers() {
		return cloneGoal(sess.Schedulers.Goal), nil
	}
	proc, _, err := s.ensureProcess(ctx)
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
	s.applyGoalUpdate(sess.ID, threadID, goal, false)
	return cloneGoal(goal), nil
}

// SetThreadGoal creates or updates a session's GoalState (and syncs Thread.GoalSet on Codex).
func (s *Service) SetThreadGoal(ctx context.Context, opts ThreadGoalSetOptions) (*GoalState, error) {
	return s.setThreadGoal(ctx, opts, true)
}

func (s *Service) setThreadGoal(ctx context.Context, opts ThreadGoalSetOptions, emit bool) (*GoalState, error) {
	sess, proj, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	if sess.EffectiveEngine() != EngineCodex || s.hasRegisteredSlashHandlers() {
		nowMs := time.Now().UnixMilli()
		next := sess.Schedulers.Goal.Clone()
		if next == nil {
			next = &GoalState{CreatedAt: nowMs}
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
		s.applyGoalUpdate(sess.ID, sess.ActiveNativeThreadID(), next, emit)
		return cloneGoal(next), nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	threadID, _, _, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return nil, err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		_, _, _, _ = s.store.UpdateSessionAny(sess.ID, false, func(st *Session) bool {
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
		return nil, err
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
	s.applyGoalUpdate(sess.ID, threadID, goal, emit)
	return cloneGoal(goal), nil
}

// ClearThreadGoal clears the active goal for sessionID.
func (s *Service) ClearThreadGoal(ctx context.Context, sessionID string) error {
	return s.clearThreadGoal(ctx, sessionID, true)
}

func (s *Service) clearThreadGoal(ctx context.Context, sessionID string, emit bool) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || sess.EffectiveEngine() != EngineCodex || s.hasRegisteredSlashHandlers() {
		s.applyGoalUpdate(sess.ID, threadID, nil, emit)
		return nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	origin := protocol.ThreadGoalMutationOriginUser
	if _, err := proc.Client.Thread.GoalClear(rpcCtx, protocol.ThreadGoalClearParams{
		ThreadID: threadID,
		Origin:   &origin,
	}); err != nil {
		return err
	}
	s.applyGoalUpdate(sess.ID, threadID, nil, emit)
	return nil
}

// InjectThreadItems appends raw Responses API items to a session thread's history.
func (s *Service) InjectThreadItems(ctx context.Context, sessionID string, items []json.RawMessage) error {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	threadID, _, _, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, 0)
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	_, err = proc.Client.Thread.InjectItems(rpcCtx, protocol.ThreadInjectItemsParams{
		ThreadID: threadID,
		Items:    items,
	})
	if err != nil {
		return err
	}
	s.retainInjectedContextItems(sess.ID, items)
	return nil
}

// StartReview launches a native Codex inline code review turn on sessionID.
func (s *Service) StartReview(ctx context.Context, opts ReviewStartOptions) (Session, string, error) {
	sess, proj, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return Session{}, "", ErrSessionNotFound
	}
	if sess.EffectiveEngine() != EngineCodex {
		return Session{}, "", errors.New("inline code review is only supported on Codex sessions")
	}
	if _, err := os.Stat(proj.RootPath); err != nil {
		return Session{}, "", fmt.Errorf("project directory unavailable: %w", err)
	}
	target, err := buildReviewTarget(opts)
	if err != nil {
		return Session{}, "", err
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return Session{}, "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()

	effRuntime := NormalizeRuntimeMode(sess.RuntimeMode)
	threadID, resolvedModel, resolvedEffort, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, effRuntime)
	if err != nil {
		return Session{}, "", err
	}
	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(sess.ID, false, nowMs)
	s.clearHeldTurnCompletion(sess.ID)
	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, nowMs)
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		if resolvedModel != "" && st.UserSelection.Model == "" {
			st.UserSelection.Model = resolvedModel
		}
		if resolvedEffort != "" && st.UserSelection.Effort == "" {
			st.UserSelection.Effort = resolvedEffort
		}
	})
	if err != nil {
		return Session{}, "", err
	}
	s.notifyIndexChanged(snap)

	pending := s.beginTurnStart(sess.ID)
	resp, err := proc.Client.Review.Start(rpcCtx, protocol.ReviewStartParams{
		ThreadID: threadID,
		Target:   target,
		Delivery: protocol.Ptr(protocol.ReviewDeliveryInline),
	})
	if err != nil {
		s.abortTurnStart(sess.ID, pending)
		s.clearTurnCycleStartedAt(sess.ID)
		failed, failSnap, _ := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.Status = "error"
			st.TurnStartedAt = nil
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(failSnap)
		return failed, "", err
	}
	_ = s.finishTurnStart(sess.ID, pending, resp.Turn.ID)
	return updated, resp.Turn.ID, nil
}

func buildReviewTarget(opts ReviewStartOptions) (protocol.ReviewTargetWrapper, error) {
	kind := strings.TrimSpace(opts.TargetKind)
	switch kind {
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

func (s *Service) applyGoalUpdate(sessionID, threadID string, goal *GoalState, emit bool) {
	if _, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *Session) bool {
		if goalsEqual(st.Schedulers.Goal, goal) {
			return false
		}
		st.Schedulers.Goal = cloneGoal(goal)
		return true
	}); err == nil && changed {
		s.notifyIndexChanged(snap)
	}
	if !emit {
		return
	}
	if goal == nil {
		s.emitEvent(SessionEvent{
			Type:      "thread_goal_cleared",
			SessionID: sessionID,
			ThreadID:  threadID,
		})
		return
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_goal_updated",
		SessionID: sessionID,
		ThreadID:  threadID,
		Goal:      cloneGoal(goal),
	})
}

func (s *Service) emitStoredGoalUpdate(sessionID string) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	s.applyGoalUpdate(sess.ID, sess.ActiveNativeThreadID(), cloneGoal(sess.Schedulers.Goal), true)
}

func goalsEqual(a, b *GoalState) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func convertProtocolGoal(g *protocol.ThreadGoal) *GoalState {
	if g == nil {
		return nil
	}
	var maxTokens int64
	if g.TokenBudget != nil && *g.TokenBudget > 0 {
		maxTokens = *g.TokenBudget
	}
	return &GoalState{
		Objective:       g.Objective,
		Status:          string(g.Status),
		MaxTokens:       maxTokens,
		UsedTokens:      g.TokensUsed,
		TimeUsedSeconds: g.TimeUsedSeconds,
		CreatedAt:       unixSecOrMsToMs(g.CreatedAt),
		UpdatedAt:       unixSecOrMsToMs(g.UpdatedAt),
	}
}

func threadStatusToSessionStatus(status protocol.ThreadStatus) string {
	switch status.(type) {
	case protocol.ThreadStatusActive, *protocol.ThreadStatusActive:
		return "running"
	case protocol.ThreadStatusSystemError, *protocol.ThreadStatusSystemError:
		return "error"
	default:
		return "idle"
	}
}

func unixSecOrMsToMs(ts int64) int64 {
	if ts <= 0 {
		return 0
	}
	if ts < 1_000_000_000_000 {
		return ts * 1000
	}
	return ts
}
