//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// ThreadIDFilterSet builds an existence lookup map from threadIDs, reporting whether a non-nil filter was supplied.
func ThreadIDFilterSet(threadIDs []string) (map[string]bool, bool) {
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

// SortExternalThreadCandidates sorts imported/discovered thread candidates newest-first by update time.
func SortExternalThreadCandidates(candidates []agentproto.ExternalThreadCandidate) {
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

// ExternalTargetProjectsByPath indexes tracked project workspaces (including symlink-resolved paths) by canonical key.
func ExternalTargetProjectsByPath(snap agentproto.IndexSnapshot, projectID string) (map[string]agentproto.Project, []agentproto.Project, error) {
	projByPath := make(map[string]agentproto.Project, len(snap.Projects)*2)
	var targetProjects []agentproto.Project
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

// LookupExternalProjectByCwd resolves a tracked Project matching rawCwd.
func LookupExternalProjectByCwd(projByPath map[string]agentproto.Project, rawCwd string) (agentproto.Project, bool) {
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
	return agentproto.Project{}, false
}

// FetchCodexThreadScopes executes paginated scope fetches with optional archived threads and Windows cwd fallback.
func FetchCodexThreadScopes(fetch func(*string, bool) error, targetCwd string, includeArchived bool, shouldFallback func() bool) error {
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
func (s *Service) ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]agentproto.ExternalThreadCandidate, error) {
	return s.ProviderExternalSessionsList(ctx, agentproto.DriverCodex, projectID, includeArchived)
}

// SyncExternalThreads fetches upstream Codex threads and imports any matching tracked project workspaces.
func (s *Service) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool) (int, agentproto.IndexSnapshot, error) {
	return s.SyncExternalThreadsSelected(ctx, projectID, includeArchived, nil)
}

// SyncExternalThreadsSelected imports upstream Codex threads matching tracked project workspaces,
// optionally restricted to threadIDs when threadIDs is non-nil.
func (s *Service) SyncExternalThreadsSelected(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	return s.ProviderExternalSessionsSync(ctx, agentproto.DriverCodex, projectID, includeArchived, threadIDs)
}

// GetThreadGoal reads and persists the current GoalState for sessionID.
func (s *Service) GetThreadGoal(ctx context.Context, sessionID string) (*agentproto.GoalState, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || sess.EffectiveEngine() != agentproto.EngineCodex || s.hasRegisteredSlashHandlers() {
		return agentproto.CloneGoal(sess.Schedulers.Goal), nil
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok || drv == nil {
		return agentproto.CloneGoal(sess.Schedulers.Goal), nil
	}
	tg, ok := drv.(ThreadGoalDriver)
	if !ok {
		return agentproto.CloneGoal(sess.Schedulers.Goal), nil
	}
	goal, err := tg.GetThreadGoal(ctx, sess)
	if err != nil {
		return nil, err
	}
	s.applyGoalUpdate(sess.ID, threadID, goal, false)
	return agentproto.CloneGoal(goal), nil
}

// SetThreadGoal creates or updates a session's GoalState (and syncs Thread.GoalSet on Codex).
func (s *Service) SetThreadGoal(ctx context.Context, opts agentproto.ThreadGoalSetOptions) (*agentproto.GoalState, error) {
	return s.setThreadGoal(ctx, opts, true)
}

func (s *Service) setThreadGoal(ctx context.Context, opts agentproto.ThreadGoalSetOptions, emit bool) (*agentproto.GoalState, error) {
	sess, proj, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	if sess.EffectiveEngine() != agentproto.EngineCodex || s.hasRegisteredSlashHandlers() {
		nowMs := time.Now().UnixMilli()
		next := sess.Schedulers.Goal.Clone()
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
		s.applyGoalUpdate(sess.ID, sess.ActiveNativeThreadID(), next, emit)
		return agentproto.CloneGoal(next), nil
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok || drv == nil {
		return nil, ErrUnsupportedCapability
	}
	tg, ok := drv.(ThreadGoalDriver)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	goal, threadID, err := tg.SetThreadGoal(ctx, sess, proj, opts)
	if err != nil {
		return nil, err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		_, _, _, _ = s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, threadID, 0)
			return true
		})
	}
	if goal != nil {
		if opts.MaxTurns > 0 {
			goal.MaxTurns = opts.MaxTurns
		}
		if opts.DeadlineUnix > 0 {
			goal.DeadlineUnix = opts.DeadlineUnix
		}
	}
	s.applyGoalUpdate(sess.ID, firstNonEmptyString(threadID, sess.ActiveNativeThreadID()), goal, emit)
	return agentproto.CloneGoal(goal), nil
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
	if threadID == "" || sess.EffectiveEngine() != agentproto.EngineCodex || s.hasRegisteredSlashHandlers() {
		s.applyGoalUpdate(sess.ID, threadID, nil, emit)
		return nil
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok || drv == nil {
		return ErrUnsupportedCapability
	}
	tg, ok := drv.(ThreadGoalDriver)
	if !ok {
		return ErrUnsupportedCapability
	}
	if err := tg.ClearThreadGoal(ctx, sess); err != nil {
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
	drv, ok := s.DriverForProfile(sess.UserSelection)
	if !ok || drv == nil {
		return ErrUnsupportedCapability
	}
	inj, ok := drv.(ThreadItemInjector)
	if !ok {
		return ErrUnsupportedCapability
	}
	threadID, err := inj.InjectThreadItems(ctx, sess, proj, items)
	if err != nil {
		return err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, threadID, 0)
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	s.retainInjectedContextItems(sess.ID, items)
	return nil
}

// StartReview launches a native Codex inline code review turn on sessionID.
func (s *Service) StartReview(ctx context.Context, opts agentproto.ReviewStartOptions) (agentproto.Session, string, error) {
	sess, proj, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return agentproto.Session{}, "", ErrSessionNotFound
	}
	if sess.EffectiveEngine() != agentproto.EngineCodex {
		return agentproto.Session{}, "", errors.New("inline code review is only supported on Codex sessions")
	}
	drv, ok := s.DriverForProfile(sess.UserSelection)
	if !ok || drv == nil {
		return agentproto.Session{}, "", ErrUnsupportedCapability
	}
	rs, ok := drv.(ReviewStarter)
	if !ok {
		return agentproto.Session{}, "", ErrUnsupportedCapability
	}
	var turnID string
	err := s.withProjectFolder(ctx, sess, proj, func(at agentproto.Session, proj agentproto.Project) (err error) {
		sess, turnID, err = rs.StartReview(ctx, at, proj, given(s, at.ID, opts))
		return err
	})
	if err != nil {
		return agentproto.Session{}, "", err
	}
	return sess, turnID, nil
}

func (s *Service) applyGoalUpdate(sessionID, threadID string, goal *agentproto.GoalState, emit bool) {
	if _, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if goalsEqual(st.Schedulers.Goal, goal) {
			return false
		}
		st.Schedulers.Goal = agentproto.CloneGoal(goal)
		return true
	}); err == nil && changed {
		s.notifyIndexChanged(snap)
	}
	if !emit {
		return
	}
	if goal == nil {
		s.emitEvent(agentproto.SessionEvent{
			Type:      "thread_goal_cleared",
			SessionID: sessionID,
			ThreadID:  threadID,
		})
		return
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "thread_goal_updated",
		SessionID: sessionID,
		ThreadID:  threadID,
		Goal:      agentproto.CloneGoal(goal),
	})
}

func (s *Service) emitStoredGoalUpdate(sessionID string) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	s.applyGoalUpdate(sess.ID, sess.ActiveNativeThreadID(), agentproto.CloneGoal(sess.Schedulers.Goal), true)
}

func goalsEqual(a, b *agentproto.GoalState) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// UnixSecOrMsToMs normalizes Unix epoch timestamps in seconds or milliseconds to milliseconds.
func UnixSecOrMsToMs(ts int64) int64 {
	if ts <= 0 {
		return 0
	}
	if ts < 1_000_000_000_000 {
		return ts * 1000
	}
	return ts
}
