//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/kongproto"
)

func (s *Server) dispatchUsageMethod(ctx context.Context, _ *clientState, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if s.usage == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "usage service unavailable")
	}

	switch method {
	case "usage.summary":
		var in kongproto.SummaryInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		sum, err := s.usage.GetSummary(ctx, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return marshalResp(sum)

	case "usage.limits":
		var in struct {
			Refresh bool `json:"refresh"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		snap := s.usage.Limits(ctx, in.Refresh)
		if s.agent != nil {
			for _, lim := range s.agent.CachedDriverUsageLimits() {
				// The agent knows which of its logins uses which account.
				if len(lim.InstanceIDs) > 0 {
					snap.Accounts, _ = kongproto.UpsertProviderAccountLimit(snap.Accounts, lim)
				}
			}
		}
		s.mu.Lock()
		s.recordAccountLimitsLocked(snap.Accounts...)
		s.mu.Unlock()
		return marshalResp(snap)

	case "usage.magpie":
		var in kongproto.MagpieUsageInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		usage, err := s.usage.MagpieUsage(ctx, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return marshalResp(usage)

	case "usage.limits.consumeResetCredit":
		var in kongproto.ConsumeResetCreditInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		res, err := s.usage.ConsumeResetCredit(ctx, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return marshalResp(res)

	case "usage.settings.update":
		var patch kongproto.UsageSettingsPatch
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &patch); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		updated, changed, err := s.usage.UpdateSettings(patch)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if changed {
			s.mu.Lock()
			s.broadcastAllLocked("usage_settings_changed", updated)
			s.mu.Unlock()
		}
		return marshalResp(updated)

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown method "+method)
	}
}
