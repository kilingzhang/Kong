//go:build !ios && !android

package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

// TestSleepRaceMentionStress hammers the exact sleep-transition boundary between:
//   - a sender posting @target messages via HandlePostMessage (doorbell wake), and
//   - the target worker finishing a turn (OnTurnSettled ParkGuard [31] -> Status="idle" -> P4 OnSessionIdle),
//
// while a busy sibling worker remains running concurrently.
// Every single posted @target message MUST be observed by the target (zero lost mentions under -race).
func TestSleepRaceMentionStress(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host, Options{
		RateLimitMax:    1000,
		RateLimitWindow: time.Minute,
	})

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Sleep-race stress test"}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	resTarget, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "target", Archetype: ArchetypeResearch, Brief: "stress target",
	})
	if err != nil {
		t.Fatalf("add target: %v", err)
	}
	resSibling, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "busy-sibling", Archetype: ArchetypeScopedEdit, Brief: "busy sibling",
	})
	if err != nil {
		t.Fatalf("add busy-sibling: %v", err)
	}

	targetID := resTarget.Added[0].SessionID
	siblingID := resSibling.Added[0].SessionID

	// Keep busy-sibling running throughout to ensure sleep-boundary recovery does not wait on siblings.
	_, _ = host.UpdateSession(siblingID, func(s *agentproto.Session) { s.Status = "running" })

	// Target reads initial brief.
	tSess, _, _ := host.FindSession(targetID)
	_ = mod.BeforeTurnStart(ctx, &tSess, &agentsvc.TurnPlan{})

	const iterations = 150
	for iter := 0; iter < iterations; iter++ {
		// Begin running turn on target.
		_, _ = host.UpdateSession(targetID, func(s *agentproto.Session) { s.Status = "running" })
		tSess, _, _ = host.FindSession(targetID)
		_ = mod.BeforeTurnStart(ctx, &tSess, &agentsvc.TurnPlan{})

		var woke atomic.Bool
		host.mu.Lock()
		host.onWake = func(sessionID, prompt string) {
			if sessionID == targetID {
				woke.Store(true)
			}
		}
		host.mu.Unlock()

		var postSeq atomic.Int64
		var wg sync.WaitGroup
		wg.Add(2)

		// Goroutine 1: post @target at the sleep boundary.
		go func(i int) {
			defer wg.Done()
			if i%3 == 0 {
				runtime.Gosched()
			}
			res, err := mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{
				Text: fmt.Sprintf("@target stress-ping-%d", i),
			})
			if err != nil {
				t.Errorf("iter %d HandlePostMessage: %v", i, err)
				return
			}
			postSeq.Store(res.Message.Seq)
		}(iter)

		// Goroutine 2: settle target's turn (P3 ParkGuard -> flip idle -> P4 OnSessionIdle).
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				runtime.Gosched()
			}
			live, _, _ := host.FindSession(targetID)
			act, err := mod.OnTurnSettled(ctx, &live, agentsvc.TurnOutcome{Status: "completed"})
			if err != nil {
				t.Errorf("iter %d OnTurnSettled: %v", i, err)
				return
			}
			if act.Kind == agentsvc.SettledContinueTurn {
				woke.Store(true)
				return
			}
			// Transition to idle (creating the realistic race window between P3 and idle flip).
			if i%5 == 0 {
				runtime.Gosched()
			}
			_, _ = host.UpdateSession(targetID, func(s *agentproto.Session) { s.Status = "idle" })
			liveIdle, _, _ := host.FindSession(targetID)
			if err := mod.OnSessionIdle(ctx, &liveIdle, agentsvc.TurnOutcome{Status: "completed"}); err != nil {
				t.Errorf("iter %d OnSessionIdle: %v", i, err)
			}
		}(iter)

		wg.Wait()

		// Confirm target either caught the mention via P3 ParkGuard, Doorbell WakeSession, or P4 Sleep-Boundary Wake.
		if !woke.Load() {
			t.Fatalf("LOST MENTION at iter %d (seq #%d): neither ParkGuard, Doorbell, nor P4 woke target!", iter, postSeq.Load())
		}
	}
}

// TestConcurrentModuleBoardDeltaAndRateLimitStress exercises concurrent workers posting,
// rate limiting, cursor-paged <= 32 KiB ReadBoardDelta streaming, and DeriveSnapshot under -race.
func TestConcurrentModuleBoardDeltaAndRateLimitStress(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host, Options{
		RateLimitMax:    8,
		RateLimitWindow: time.Minute,
	})

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	swarmID, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Concurrent delta stress"})
	if err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}

	const workers = 6
	workerIDs := make([]string, workers)
	for i := 0; i < workers; i++ {
		res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
			Action: "add", Name: fmt.Sprintf("w-%d", i), Archetype: ArchetypeResearch, Brief: "run",
		})
		if err != nil {
			t.Fatalf("add w-%d: %v", i, err)
		}
		workerIDs[i] = res.Added[0].SessionID
	}

	var wg sync.WaitGroup
	var rateLimitedCount atomic.Int64
	payloadPad := strings.Repeat("x", 2048)

	// Concurrent posters (each attempts 14 posts; rate limit caps each at 8).
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 14; j++ {
				_, err := mod.HandlePostMessage(ctx, workerIDs[idx], PostMessageArgs{
					Text: fmt.Sprintf("worker-%d post-%d %s", idx, j, payloadPad),
				})
				if errors.Is(err, ErrRateLimited) {
					rateLimitedCount.Add(1)
				} else if err != nil {
					t.Errorf("unexpected post error: %v", err)
				}
			}
		}(i)
	}

	// Concurrent bounded delta readers & snapshot derivers.
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 3; r++ {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			var cursor int64
			for {
				select {
				case <-stopReaders:
					return
				default:
					delta, err := mod.ReadBoardDelta(swarmID, cursor, 64*1024)
					if err != nil {
						t.Errorf("ReadBoardDelta: %v", err)
						return
					}
					raw, _ := json.Marshal(delta)
					if len(raw) > MaxBoardDeltaBytes {
						t.Errorf("delta exceeded 32 KiB cap: %d bytes", len(raw))
						return
					}
					if delta.LastSeq > cursor {
						cursor = delta.LastSeq
					}
					if _, err := mod.DeriveSnapshot(swarmID); err != nil {
						t.Errorf("DeriveSnapshot: %v", err)
						return
					}
				}
			}
		}()
	}

	wg.Wait()
	close(stopReaders)
	readerWG.Wait()

	if rateLimitedCount.Load() != int64(workers*(14-8)) {
		t.Fatalf("expected %d rate-limited posts, got %d", workers*(14-8), rateLimitedCount.Load())
	}

	// Drain entire board via ReadBoardDelta and confirm every frame <= 32 KiB and all seqs delivered.
	head, err := mod.Board().HeadSeq(swarmID)
	if err != nil {
		t.Fatalf("HeadSeq: %v", err)
	}
	// 6 briefs + 6*8 accepted posts = 54 total messages.
	if head != int64(workers+workers*8) {
		t.Fatalf("head = %d, want %d", head, workers+workers*8)
	}
	var cursor int64
	var totalMsgs int
	for {
		delta, err := mod.ReadBoardDelta(swarmID, cursor, MaxBoardDeltaBytes)
		if err != nil {
			t.Fatalf("final drain ReadBoardDelta: %v", err)
		}
		raw, _ := json.Marshal(delta)
		if len(raw) > MaxBoardDeltaBytes {
			t.Fatalf("drain delta exceeded 32 KiB: %d", len(raw))
		}
		totalMsgs += len(delta.Messages)
		cursor = delta.LastSeq
		if !delta.HasMore {
			break
		}
	}
	if int64(totalMsgs) != head || cursor != head {
		t.Fatalf("drained %d messages (cursor=%d), want head=%d", totalMsgs, cursor, head)
	}
}
