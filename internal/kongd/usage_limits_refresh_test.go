//go:build !ios && !android

package kongd

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/usagesvc"
)

func TestUsageLimitsRefreshLoop(t *testing.T) {
	var live atomic.Int32
	home := t.TempDir()
	usage, err := usagesvc.New(usagesvc.Options{
		StateDir: home,
		HomeDir:  home,
		Env: map[string]string{
			"CLAUDE_USAGE_LIMITS_DISABLE": "1",
			"GROK_HOME":                   home,
			"GROK_LIMITS_DISABLE":         "1",
			"OPENCODE_DATA_DIR":           "off",
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		LimitsProvider: func(_ context.Context, refresh bool) []kongproto.ProviderAccountLimits {
			if refresh {
				live.Add(1)
			}
			return []kongproto.ProviderAccountLimits{{
				Driver:     kongproto.ProviderCodex,
				AccountKey: "a@example.com",
				Email:      "a@example.com",
				CheckedAt:  time.Now().UTC().Format(time.RFC3339),
				Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 12}},
			}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{usage: usage}

	stop := s.startUsageLimitsRefresh(context.Background(), time.Millisecond, time.Millisecond)
	deadline := time.Now().Add(5 * time.Second)
	for live.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	stop()

	if got := live.Load(); got < 2 {
		t.Fatalf("live reads = %d, want the loop to repeat", got)
	}
	after := live.Load()
	time.Sleep(10 * time.Millisecond)
	if live.Load() != after {
		t.Fatal("loop kept reading after stop")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.accountLimits) != 1 || len(s.accountLimits[0].Windows) != 1 {
		t.Fatalf("recorded limits = %+v", s.accountLimits)
	}
}
