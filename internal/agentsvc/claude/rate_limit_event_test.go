package claude

import (
	"encoding/json"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

// An event names one window. The others keep the time they were read, so that a
// newer reading of theirs is not taken for the older one.
func TestRateLimitEventDatesOnlyItsWindow(t *testing.T) {
	var sent []kongproto.ProviderAccountLimits
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), PurePATHOnly: true, OnRateLimitsUpdated: func(lim kongproto.ProviderAccountLimits) { sent = append(sent, lim) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	d := NewDriver(Options{Service: svc})
	const yesterday = "2026-12-30T10:00:00Z"
	d.rt.mu.Lock()
	d.rt.probesByInstance["default"] = &claudeInstanceProbeEntry{status: agentproto.ClaudeStatus{Email: "a@example.com", UsageLimits: &kongproto.ProviderAccountLimits{
		Driver: kongproto.ProviderClaude, AccountKey: "claude:a@example.com", Email: "a@example.com", CheckedAt: yesterday,
		Windows: []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 5}, {ID: "seven_day", UsedPercent: 15}},
	}}}
	d.rt.mu.Unlock()

	start := time.Now().UTC().Truncate(time.Second)
	event := json.RawMessage(`{"rate_limit_info":{"rateLimitType":"five_hour","utilization":0.4}}`)
	d.HandleClaudeRateLimitEventForInstance("claude:default", event)
	d.HandleClaudeRateLimitEventForInstance("lab", event)
	if len(sent) != 2 {
		t.Fatalf("%d updates, want 2", len(sent))
	}
	got := sent[0]
	at, err := time.Parse(time.RFC3339, got.Windows[0].CheckedAt)
	if err != nil || at.Before(start) || got.Windows[0].UsedPercent != 40 {
		t.Fatalf("the window of the event: %+v (%v)", got.Windows[0], err)
	}
	if got.CheckedAt != yesterday || got.Windows[1].CheckedAt != "" || got.Windows[1].UsedPercent != 15 {
		t.Fatalf("the rest of the reading: %+v", got)
	}
	// A login without a reading starts one.
	if first := sent[1]; first.CheckedAt == "" || first.AccountKey != "claude:lab" || len(first.Windows) != 1 {
		t.Fatalf("the first reading of a login: %+v", first)
	}
}
