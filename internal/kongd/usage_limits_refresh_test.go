//go:build !ios && !android

package kongd

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/usagesvc"
)

// newLimitsCountingUsage returns a usage service with one made-up account that
// counts the live quota reads asked of it.
func newLimitsCountingUsage(t *testing.T) (*usagesvc.Service, *atomic.Int32) {
	t.Helper()
	live := new(atomic.Int32)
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
	return usage, live
}

func waitForLiveReads(live *atomic.Int32, want int32) {
	deadline := time.Now().Add(5 * time.Second)
	for live.Load() < want && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
}

func TestUsageLimitsRefreshLoop(t *testing.T) {
	usage, live := newLimitsCountingUsage(t)
	s := &Server{usage: usage}

	stop := s.startUsageLimitsRefresh(context.Background(), time.Millisecond, func() time.Duration {
		s.quotas.used.Store(true)
		return time.Millisecond
	})
	waitForLiveReads(live, 2)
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
	if len(s.quotas.accounts) != 1 || len(s.quotas.accounts[0].Windows) != 1 {
		t.Fatalf("recorded limits = %+v", s.quotas.accounts)
	}
}

// Nothing changes the numbers while no agent works on a computer, and a check
// starts whole programs, so most of them are left out until one works again.
func TestUsageLimitsRefreshRestsWhileNoAgentWorks(t *testing.T) {
	usage, live := newLimitsCountingUsage(t)
	synctest.Test(t, func(t *testing.T) {
		s := &Server{usage: usage}
		stop := s.startUsageLimitsRefresh(t.Context(), usageLimitsFirstRefresh, func() time.Duration { return 5 * time.Minute })
		defer stop()
		reads := func(d time.Duration) int32 {
			before := live.Load()
			time.Sleep(d)
			synctest.Wait()
			return live.Load() - before
		}
		if got := reads(time.Minute); got != 1 {
			t.Fatalf("live reads after start = %d, want 1", got)
		}
		if got := reads(10 * time.Hour); got < 20 || got > 24 {
			t.Fatalf("live reads in ten quiet hours = %d, want one each 25 minutes", got)
		}
		s.buildAgentServiceOptions(nil, daemonctl.Config{}, "", nil).OnSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: "s1"})
		if got := reads(5 * time.Minute); got != 1 {
			t.Fatalf("live reads in the 5 minutes after an agent worked = %d, want 1", got)
		}
	})
}

// A shorter interval counts from the last check and takes effect at once, not
// after the old wait ran out.
func TestUsageLimitsRefreshFollowsANewInterval(t *testing.T) {
	usage, live := newLimitsCountingUsage(t)
	s := &Server{usage: usage, quotas: usageLimitsState{retime: make(chan struct{}, 1)}}
	var interval atomic.Int64
	interval.Store(int64(time.Hour))

	stop := s.startUsageLimitsRefresh(context.Background(), time.Millisecond, func() time.Duration {
		return time.Duration(interval.Load())
	})
	defer stop()
	waitForLiveReads(live, 1)
	time.Sleep(20 * time.Millisecond)
	if got := live.Load(); got != 1 {
		t.Fatalf("live reads = %d, want 1 while the interval is an hour", got)
	}

	interval.Store(int64(time.Millisecond))
	s.retimeUsageLimitsRefresh()
	waitForLiveReads(live, 2)
	if got := live.Load(); got < 2 {
		t.Fatalf("live reads = %d, want the new interval to apply without a restart", got)
	}
}

func TestUsageLimitsRefreshIntervalSetting(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "kong-usageint-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	srv, stop := startTestServerAtDir(t, dir, daemonctl.Config{})
	if got := srv.usageLimitsRefreshInterval(); got != 5*time.Minute {
		t.Fatalf("default interval = %v, want 5m", got)
	}
	set := func(minutes int) time.Duration {
		t.Helper()
		cfg := srv.RedactedNodeConfig()
		cfg.Usage.LimitsRefreshMinutes = minutes
		if _, apiErr := srv.updateNodeConfig(t.Context(), cfg); apiErr != nil {
			t.Fatalf("set %d minutes: %v", minutes, apiErr)
		}
		return srv.usageLimitsRefreshInterval()
	}
	if got := set(99999); got != 24*time.Hour {
		t.Fatalf("interval over the limit = %v, want 24h", got)
	}
	if got := set(-3); got != 5*time.Minute {
		t.Fatalf("negative interval = %v, want the default", got)
	}
	if got := set(15); got != 15*time.Minute {
		t.Fatalf("interval = %v, want 15m", got)
	}
	// A device with an older Kong writes the config back without this field.
	if got := set(0); got != 15*time.Minute {
		t.Fatalf("interval after an update without it = %v, want 15m kept", got)
	}
	stop()

	again, _ := startTestServerAtDir(t, dir, daemonctl.Config{})
	if got := again.usageLimitsRefreshInterval(); got != 15*time.Minute {
		t.Fatalf("interval after a restart = %v, want 15m", got)
	}
}

// Saving a new interval wakes the background check; saving anything else does not.
func TestUsageLimitsRefreshIntervalChangeWakesTheCheck(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "kong-usagewake-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &Server{db: db, settings: defaultServerSettings(), quotas: usageLimitsState{retime: make(chan struct{}, 1)}}

	save := func(minutes int) bool {
		t.Helper()
		s.docs.configMu.Lock()
		cfg := kongproto.CloneNodeConfig(s.loadNodeConfigLocked())
		s.docs.configMu.Unlock()
		cfg.Terminal.CustomShell += "x"
		cfg.Usage.LimitsRefreshMinutes = minutes
		if _, apiErr := s.updateNodeConfig(t.Context(), cfg); apiErr != nil {
			t.Fatalf("save %d minutes: %v", minutes, apiErr)
		}
		select {
		case <-s.quotas.retime:
			return true
		default:
			return false
		}
	}
	if !save(20) {
		t.Fatal("a new interval did not wake the check")
	}
	if save(20) {
		t.Fatal("an unrelated change woke the check")
	}
}
