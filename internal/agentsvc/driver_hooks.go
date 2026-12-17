//go:build !ios && !android

package agentsvc

import (
	"context"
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

func (s *Service) resolveHooksContext(driver, sessionID string, cwds []string, threadID string) (ProviderDriver, HooksProvider, []string, string, error) {
	resolvedDriver := strings.TrimSpace(driver)
	resolvedThreadID := strings.TrimSpace(threadID)
	seenCwd := make(map[string]bool, len(cwds))
	resolvedCwds := make([]string, 0, len(cwds)+1)
	for _, raw := range cwds {
		c := strings.TrimSpace(raw)
		if c == "" || seenCwd[c] {
			continue
		}
		seenCwd[c] = true
		resolvedCwds = append(resolvedCwds, c)
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		if sess, proj, ok := s.store.FindSession(sid); ok {
			if resolvedDriver == "" {
				resolvedDriver = sess.EffectiveEngine()
			}
			if resolvedThreadID == "" {
				if resolvedDriver != "" {
					resolvedThreadID = sess.NativeThreadIDForEngine(resolvedDriver)
				}
				if resolvedThreadID == "" && (resolvedDriver == "" || strings.EqualFold(resolvedDriver, sess.ActiveEngine())) {
					resolvedThreadID = sess.ActiveNativeThreadID()
				}
			}
			if cwd := strings.TrimSpace(s.resolveSessionCwd(sess, proj)); cwd != "" && !seenCwd[cwd] {
				seenCwd[cwd] = true
				resolvedCwds = append(resolvedCwds, cwd)
			}
		}
	}
	if resolvedDriver == "" {
		return nil, nil, nil, "", ErrUnsupportedCapability
	}
	drv, ok := s.driverForSessionOrName(resolvedDriver, sessionID)
	if !ok {
		return nil, nil, nil, "", ErrUnsupportedCapability
	}
	hp, ok := drv.(HooksProvider)
	if !ok {
		return nil, nil, nil, "", ErrUnsupportedCapability
	}
	return drv, hp, resolvedCwds, resolvedThreadID, nil
}

// ProviderHooksList lists configured hooks and trust status for a driver or session.
func (s *Service) ProviderHooksList(ctx context.Context, driver, sessionID string, cwds []string, threadID string) (agentproto.HooksListResult, error) {
	_, hp, resolvedCwds, resolvedThreadID, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return hp.ListHooks(ctx, resolvedCwds, resolvedThreadID)
}

// ProviderHooksTrust approves and trusts modified or untrusted hooks for a driver or session.
func (s *Service) ProviderHooksTrust(ctx context.Context, driver, sessionID string, cwds []string, threadID string, targets []agentproto.HookTrustTarget, all bool) (agentproto.HooksListResult, error) {
	_, hp, resolvedCwds, resolvedThreadID, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return hp.TrustHooks(ctx, resolvedCwds, resolvedThreadID, targets, all)
}

// ProviderHooksSetEnabled toggles whether a configurable hook is enabled.
func (s *Service) ProviderHooksSetEnabled(ctx context.Context, driver, sessionID string, cwds []string, threadID, key string, enabled bool) (agentproto.HooksListResult, error) {
	_, hp, resolvedCwds, resolvedThreadID, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return hp.SetHookEnabled(ctx, resolvedCwds, resolvedThreadID, key, enabled)
}
