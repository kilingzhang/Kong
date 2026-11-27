package usagesvc

import (
	"context"
)

func (s *Service) claudeCLIUsageProbe(ctx context.Context) (usageRaw map[string]any, subType string, email string, ok bool) {
	u, sub, em, status := s.claudeCLIUsageProbeDetailed(ctx)
	return u, sub, em, status == claudeCLIProbeOK
}
