package settings

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

func TestApplyClaudeStatusForwardsUsageLimits(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	s := New(host)

	s.ApplyClaudeStatus(kit.LocalServerID, agentproto.ClaudeStatus{Installed: true})
	if len(host.rateLimits) != 0 {
		t.Fatalf("expected no rate limit event when UsageLimits is nil, got %+v", host.rateLimits)
	}

	lim := &kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "claude:remote@example.com",
		CheckedAt:  "2026-12-06T10:00:00Z",
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100}},
	}
	s.ApplyClaudeStatus("host:remote-1", agentproto.ClaudeStatus{
		Installed:   true,
		Probed:      true,
		UsageLimits: lim,
	})
	if len(host.rateLimits) != 1 {
		t.Fatalf("expected 1 forwarded rate limit event, got %+v", host.rateLimits)
	}
	if host.rateLimits[0].serverID != "host:remote-1" || host.rateLimits[0].lim.AccountKey != "claude:remote@example.com" {
		t.Fatalf("unexpected forwarded event: %+v", host.rateLimits[0])
	}
}
