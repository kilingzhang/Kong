//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// TestBotReportStaysUnreadBehindAQueuedRun checks that a report needing the
// user stays unread when another routine was queued behind its run and ends
// quietly, and that it stays the bot's latest line until the user reads it.
func TestBotReportStaysUnreadBehindAQueuedRun(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Watcher")
	first := env.addRoutine(t, b, "Morning brief")
	second := env.addRoutine(t, b, "CI check")
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou, Headline: "Release waits on you"}, reply: "Blocked."})
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNothing, Headline: "Quiet"}, reply: "Checked."})
	if _, err := env.svc.RunScheduledTaskNow(context.Background(), first.ID); err != nil {
		t.Fatalf("RunScheduledTaskNow: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for env.svc.TurnOrigin(b.ChatSessionID) == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := env.svc.RunScheduledTaskNow(context.Background(), second.ID); err != nil {
		t.Fatalf("RunScheduledTaskNow: %v", err)
	}
	if n := len(env.svc.QueuedTurns(b.ChatSessionID)); n != 1 {
		t.Fatalf("queued turns = %d, want the second routine queued", n)
	}
	close(hold)
	env.waitReports(t, b.ID, 2)
	waitForSessionIdle(t, env.svc, b.ChatSessionID)
	v := env.view(t, b.ID)
	if !env.chat(t, b).HasUnread || v.AttentionCount != 1 || v.State != agentproto.BotStateNeedsYou {
		t.Fatalf("after a queued quiet run: unread=%v %+v, want the needs-you report unread", env.chat(t, b).HasUnread, v)
	}
	if v.LatestHeadline != "Release waits on you" || v.LatestReportStatus != agentproto.BotReportNeedsYou {
		t.Fatalf("latest = %q (%s), want the unread needs-you report over the later quiet one", v.LatestHeadline, v.LatestReportStatus)
	}
	if _, _, err := env.svc.MarkSessionRead(b.ChatSessionID); err != nil {
		t.Fatalf("MarkSessionRead: %v", err)
	}
	if v := env.view(t, b.ID); v.AttentionCount != 0 || v.LatestReportStatus != agentproto.BotReportNothing {
		t.Fatalf("after reading: %+v, want the newest report latest again", v)
	}
}

// TestParallelWatchAddsMakeOneHeartbeat checks that two watch items added at
// once to a bot without a heartbeat give it one heartbeat, not two.
func TestParallelWatchAddsMakeOneHeartbeat(t *testing.T) {
	for i := 0; i < 10; i++ {
		env := newBotReportEnv(t)
		b := env.createBot(t, "Scout")
		var wg sync.WaitGroup
		for _, text := range []string{"CI on main", "Open pull requests"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := env.svc.AddBotWatchItem(b.ID, text, 0); err != nil {
					t.Errorf("AddBotWatchItem: %v", err)
				}
			}()
		}
		wg.Wait()
		n := 0
		for _, task := range env.svc.ListScheduledTasks().Tasks {
			if task.BotID == b.ID {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("two watch adds at once made %d heartbeats", n)
		}
	}
}

// TestDeletedBotKeepsNoHeartbeatState checks that a heartbeat finishing after
// its bot was deleted, and a watch item added then, leave nothing behind.
func TestDeletedBotKeepsNoHeartbeatState(t *testing.T) {
	env := newBotReportEnv(t)
	b := env.createBot(t, "Scout")
	if err := env.svc.AddBotWatchItem(b.ID, "CI on main", 0); err != nil {
		t.Fatalf("AddBotWatchItem: %v", err)
	}
	if err := env.svc.DeleteBot(context.Background(), b.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	env.svc.finishBotHeartbeat(botHeartbeatPlan{botID: b.ID}, false)
	if err := env.svc.AddBotWatchItem(b.ID, "Open pull requests", 0); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("watch add after delete = %v, want ErrBotNotFound", err)
	}
	env.svc.bots.mu.Lock()
	_, kept := env.svc.bots.meta.Heartbeats[b.ID]
	env.svc.bots.mu.Unlock()
	if kept {
		t.Fatal("a deleted bot's heartbeat state came back")
	}
	for _, task := range env.svc.ListScheduledTasks().Tasks {
		if task.BotID == b.ID {
			t.Fatalf("a deleted bot kept the routine %+v", task)
		}
	}
}
