//go:build !ios && !android

package swarm

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func waitSwarmCond(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestSwarmAddRetriesInitialWakeAndEmitsFailureEvent(t *testing.T) {
	origDelay := swarmInitialWakeRetryDelay
	swarmInitialWakeRetryDelay = 10 * time.Millisecond
	t.Cleanup(func() { swarmInitialWakeRetryDelay = origDelay })

	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)
	coord := host.AddRootSession("coord-1", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Ship"}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}

	var calls atomic.Int32
	host.mu.Lock()
	host.wakeErrFn = func(sessionID, prompt string) error {
		if calls.Add(1) == 1 {
			return errors.New("temporary busy")
		}
		return nil
	}
	host.mu.Unlock()

	res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add",
		Name:   "worker-a",
		Brief:  "Do part A",
	})
	if err != nil {
		t.Fatalf("HandleManage(add) retry case: %v", err)
	}
	if len(res.Added) != 1 {
		t.Fatalf("expected 1 added member, got %+v", res.Added)
	}
	if wakes := host.WakesFor(res.Added[0].SessionID); len(wakes) != 1 {
		t.Fatalf("expected 1 successful wake after retry, got %d", len(wakes))
	}

	host.mu.Lock()
	host.wakeErrFn = func(sessionID, prompt string) error {
		return errors.New("persistent offline")
	}
	host.mu.Unlock()
	if _, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add",
		Name:   "worker-b",
		Brief:  "Do part B",
	}); err != nil {
		t.Fatalf("HandleManage(add) persistent fail case: %v", err)
	}
	foundFail := false
	for _, ev := range host.EventsFor(coord.ID) {
		if ev.EventKind == "wake_failed" && strings.Contains(ev.Title, "worker-b") && strings.Contains(ev.Detail, "persistent offline") {
			foundFail = true
			break
		}
	}
	if !foundFail {
		t.Fatalf("expected wake_failed scheduler event on persistent initial wake failure, got %+v", host.EventsFor(coord.ID))
	}
}

func TestBoardStoreListSwarmIDs(t *testing.T) {
	stateDir := t.TempDir()
	bs := NewBoardStore(stateDir, nil, nil)
	if err := bs.InitSwarm("swarm-disk", agentproto.SwarmPlan{Goal: "Test"}, nil); err != nil {
		t.Fatalf("InitSwarm: %v", err)
	}
	// Extra non-dir noise under swarms/ should be ignored.
	if err := os.WriteFile(filepath.Join(stateDir, "swarms", "README.txt"), []byte("ignore"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Simulate cold startup with empty in-memory map + one newly added memory-only entry.
	bs2 := NewBoardStore(stateDir, nil, nil)
	bs2.mu.Lock()
	bs2.swarms["swarm-mem"] = &swarmData{swarmID: "swarm-mem", loaded: true}
	bs2.mu.Unlock()
	got := bs2.ListSwarmIDs()
	want := []string{"swarm-disk", "swarm-mem"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListSwarmIDs() = %v, want %v", got, want)
	}
}

func TestSwarmReconcilePendingSwarms(t *testing.T) {
	t.Run("recovers_multiple_idle_workers_after_restart", func(t *testing.T) {
		ctx := context.Background()
		stateDir := t.TempDir()
		host1 := newMockSchedulerHost(stateDir)
		mod1 := New(host1)
		coord := host1.AddRootSession("coord-rec", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
		if _, err := mod1.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Recover"}); err != nil {
			t.Fatalf("StartCollaboration: %v", err)
		}
		w1, err := mod1.HandleManage(ctx, coord.ID, ManageArgs{Action: "add", Name: "alpha", Brief: "Task 1"})
		if err != nil {
			t.Fatal(err)
		}
		w2, err := mod1.HandleManage(ctx, coord.ID, ManageArgs{Action: "add", Name: "beta", Brief: "Task 2"})
		if err != nil {
			t.Fatal(err)
		}

		// Simulate server restart: new Module backed by same stateDir with settled sessions having unread briefs.
		host2 := newMockSchedulerHost(stateDir)
		for _, id := range []string{coord.ID, w1.Added[0].SessionID, w2.Added[0].SessionID} {
			s, _, _ := host1.FindSession(id)
			host2.mu.Lock()
			host2.sessions[id] = cloneTestSession(s)
			host2.mu.Unlock()
		}
		mod2 := New(host2)
		mod2.ReconcilePendingSwarms(ctx, 20*time.Millisecond)

		waitSwarmCond(t, 2*time.Second, func() bool {
			return len(host2.WakesFor(w1.Added[0].SessionID)) == 1 && len(host2.WakesFor(w2.Added[0].SessionID)) == 1
		}, "expected startup reconciliation to wake both idle workers with unread mentions")
	})

	t.Run("respects_restart_grace_for_interrupted_members_and_wakes_coordinator_when_workers_done", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stateDir := t.TempDir()
		host1 := newMockSchedulerHost(stateDir)
		mod1 := New(host1)
		coord := host1.AddRootSession("coord-grace", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
		if _, err := mod1.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Grace"}); err != nil {
			t.Fatal(err)
		}
		w1, err := mod1.HandleManage(ctx, coord.ID, ManageArgs{Action: "add", Name: "gamma", Brief: "Task G"})
		if err != nil {
			t.Fatal(err)
		}

		host2 := newMockSchedulerHost(stateDir)
		for _, id := range []string{coord.ID, w1.Added[0].SessionID} {
			s, _, _ := host1.FindSession(id)
			if id == w1.Added[0].SessionID {
				s.Status = "interrupted"
				s.InterruptedByRestart = true
			}
			host2.mu.Lock()
			host2.sessions[id] = cloneTestSession(s)
			host2.mu.Unlock()
		}
		mod2 := New(host2)
		mod2.ReconcilePendingSwarms(ctx, 80*time.Millisecond)

		time.Sleep(30 * time.Millisecond)
		if got := len(host2.WakesFor(w1.Added[0].SessionID)); got != 0 {
			t.Fatalf("expected restart-interrupted worker not to wake before grace, got %d", got)
		}
		waitSwarmCond(t, 2*time.Second, func() bool {
			return len(host2.WakesFor(w1.Added[0].SessionID)) == 1
		}, "expected restart-interrupted worker to wake after grace")

		// Now mark worker [done] without mentioning @coordinator; startup recovery should wake coordinator.
		if _, err := mod2.HandlePostMessage(ctx, w1.Added[0].SessionID, PostMessageArgs{Text: "[done] finished without tagging coordinator"}); err != nil {
			t.Fatal(err)
		}
		host2.ClearWakes()
		_, _ = host2.UpdateSession(w1.Added[0].SessionID, func(s *agentproto.Session) {
			s.Status = "idle"
			s.InterruptedByRestart = false
		})
		mod3 := New(host2)
		mod3.ReconcilePendingSwarms(ctx, 10*time.Millisecond)
		waitSwarmCond(t, 2*time.Second, func() bool {
			return len(host2.WakesFor(coord.ID)) == 1
		}, "expected startup recovery to wake coordinator when all workers are done")
	})
}
