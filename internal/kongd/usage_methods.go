//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/usagesvc"
)

func (s *Server) dispatchUsageMethod(ctx context.Context, _ *controlConn, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	if s.usage == nil {
		return nil, NewAPIError(ErrCodeInternal, 500, "usage service unavailable")
	}

	switch method {
	case "usage.summary":
		var in usagesvc.SummaryInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		sum, err := s.usage.GetSummary(ctx, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return marshalResp(sum)

	case "usage.rates.refresh":
		pr, err := s.usage.RefreshRates(ctx)
		if err != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		return marshalResp(pr)

	case "usage.limits":
		var in struct {
			Refresh bool `json:"refresh"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		return marshalResp(s.usage.Limits(ctx, in.Refresh))

	case "usage.limits.consumeResetCredit":
		var in usagesvc.ConsumeResetCreditInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		res, err := s.usage.ConsumeResetCredit(ctx, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return marshalResp(res)

	case "usage.settings.get":
		return marshalResp(s.usage.Settings())

	case "usage.settings.update":
		var patch usagesvc.UsageSettingsPatch
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &patch); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		updated, changed, err := s.usage.UpdateSettings(patch)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if changed {
			s.mu.Lock()
			s.broadcastAllLocked("usage_settings_changed", updated)
			s.mu.Unlock()
		}
		return marshalResp(updated)

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "unknown method "+method)
	}
}
