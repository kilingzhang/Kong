//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// HooksProvider is optionally implemented by a ProviderDriver that supports listing,
// trusting, and toggling configured hooks (for example Codex hooks).
type HooksProvider interface {
	ListHooks(ctx context.Context, cwds []string, threadID string) (agentproto.HooksListResult, error)
	TrustHooks(ctx context.Context, cwds []string, threadID string, targets []agentproto.HookTrustTarget, all bool) (agentproto.HooksListResult, error)
	SetHookEnabled(ctx context.Context, cwds []string, threadID string, key string, enabled bool) (agentproto.HooksListResult, error)
}

// hooksQuery is whose hooks a request is about.
type hooksQuery struct {
	provider HooksProvider
	engine   string
	cwds     []string
	threadID string
	// borrower is the session, when its project is on another computer.
	borrower *agentproto.Session
	project  agentproto.Project
}

func (s *Service) resolveHooksContext(driver, sessionID string, cwds []string, threadID string) (hooksQuery, error) {
	q := hooksQuery{engine: strings.TrimSpace(driver), threadID: strings.TrimSpace(threadID)}
	addCwd := func(raw string) {
		if c := strings.TrimSpace(raw); c != "" && !slices.Contains(q.cwds, c) {
			q.cwds = append(q.cwds, c)
		}
	}
	for _, raw := range cwds {
		addCwd(raw)
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		if sess, proj, ok := s.store.FindSession(sid); ok {
			if q.engine == "" {
				q.engine = sess.EffectiveEngine()
			}
			if q.threadID == "" {
				if q.engine != "" {
					q.threadID = sess.NativeThreadIDForEngine(q.engine)
				}
				if q.threadID == "" && (q.engine == "" || strings.EqualFold(q.engine, sess.ActiveEngine())) {
					q.threadID = sess.ActiveNativeThreadID()
				}
			}
			if sess.ProjectHost != "" {
				q.borrower, q.project = &sess, proj
				// The app knows the project by its folder on its own computer.
				q.cwds = nil
			}
			addCwd(s.resolveSessionCwd(sess, proj))
		}
	}
	if q.engine == "" {
		return hooksQuery{}, ErrUnsupportedCapability
	}
	drv, ok := s.driverForSessionOrName(q.engine, sessionID)
	if !ok {
		return hooksQuery{}, ErrUnsupportedCapability
	}
	if q.provider, ok = drv.(HooksProvider); !ok {
		return hooksQuery{}, ErrUnsupportedCapability
	}
	return q, nil
}

// ProviderHooksList lists configured hooks and trust status for a driver or session.
func (s *Service) ProviderHooksList(ctx context.Context, driver, sessionID string, cwds []string, threadID string) (agentproto.HooksListResult, error) {
	q, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	res, err := q.provider.ListHooks(ctx, q.cwds, q.threadID)
	if err != nil || q.borrower == nil {
		return res, err
	}
	hooks, err := s.projectHooks(ctx, q)
	return s.withProjectHooks(q, res, hooks, err), nil
}

// ProviderHooksTrust approves and trusts modified or untrusted hooks for a driver or session.
func (s *Service) ProviderHooksTrust(ctx context.Context, driver, sessionID string, cwds []string, threadID string, targets []agentproto.HookTrustTarget, all bool) (agentproto.HooksListResult, error) {
	q, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	if q.borrower == nil {
		return q.provider.TrustHooks(ctx, q.cwds, q.threadID, targets, all)
	}
	hooks, err := s.projectHooks(ctx, q)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	everyHook := all && len(targets) == 0
	named := func(id string) bool {
		return slices.ContainsFunc(targets, func(t agentproto.HookTrustTarget) bool { return strings.TrimSpace(t.Key) == id })
	}
	if err := s.chooseProjectHooks(q, func(choices map[string]agentproto.HookChoice) {
		for _, h := range hooks {
			if everyHook || named(h.ID) {
				choice := choices[h.ID]
				choice.Approved = true
				choices[h.ID] = choice
			}
		}
	}); err != nil {
		return agentproto.HooksListResult{}, err
	}
	targets = slices.DeleteFunc(slices.Clone(targets), func(t agentproto.HookTrustTarget) bool {
		return isProjectHook(hooks, strings.TrimSpace(t.Key))
	})
	var res agentproto.HooksListResult
	if everyHook || len(targets) > 0 {
		res, err = q.provider.TrustHooks(ctx, q.cwds, q.threadID, targets, all)
	} else {
		res, err = q.provider.ListHooks(ctx, q.cwds, q.threadID)
	}
	if err != nil {
		return res, err
	}
	return s.withProjectHooks(q, res, hooks, nil), nil
}

// ProviderHooksSetEnabled toggles whether a configurable hook is enabled.
func (s *Service) ProviderHooksSetEnabled(ctx context.Context, driver, sessionID string, cwds []string, threadID, key string, enabled bool) (agentproto.HooksListResult, error) {
	q, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	if q.borrower == nil {
		return q.provider.SetHookEnabled(ctx, q.cwds, q.threadID, key, enabled)
	}
	hooks, listErr := s.projectHooks(ctx, q)
	var res agentproto.HooksListResult
	if id := strings.TrimSpace(key); isProjectHook(hooks, id) {
		if err := s.chooseProjectHooks(q, func(choices map[string]agentproto.HookChoice) {
			choice := choices[id]
			choice.Off = !enabled
			choices[id] = choice
		}); err != nil {
			return res, err
		}
		res, err = q.provider.ListHooks(ctx, q.cwds, q.threadID)
	} else {
		res, err = q.provider.SetHookEnabled(ctx, q.cwds, q.threadID, key, enabled)
	}
	if err != nil {
		return res, err
	}
	return s.withProjectHooks(q, res, hooks, listErr), nil
}
