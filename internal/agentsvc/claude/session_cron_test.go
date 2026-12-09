//go:build !ios && !android

package claude

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
)

func TestClaudeCronCreateDeleteAndFire(t *testing.T) {
	cs := &Session{}
	cs.handleClaudeCronCreate(
		json.RawMessage(`{"cron":"*/10 * * * *","prompt":"check the deploy","recurring":true}`),
		json.RawMessage(`{"id":"c046c2c1","humanSchedule":"Every 10 minutes","recurring":true,"durable":false,"nextFireAt":1792164825323.917}`),
		nil,
	)

	cs.mu.Lock()
	job, ok := cs.tasks.claudeCrons["c046c2c1"]
	cs.mu.Unlock()
	if !ok {
		t.Fatal("expected created cron job")
	}
	if job.Cron != "*/10 * * * *" || job.HumanSchedule != "Every 10 minutes" || !job.Recurring {
		t.Fatalf("unexpected cron job: %+v", job)
	}
	if job.NextFireAt != 1792164825323 {
		t.Fatalf("unexpected next fire time: %d", job.NextFireAt)
	}
	if !cs.hasActiveClaudeCronLocked() {
		t.Fatal("expected active cron to pin the process")
	}

	cs.handleClaudeScheduledTaskFire(protocol.ScheduledTaskFireEvent{
		TaskID:   "c046c2c1",
		Cron:     "*/10 * * * *",
		CronKind: "loop",
		TaskKind: "loop",
		Prompt:   "check the deploy",
	})
	cs.mu.Lock()
	job = cs.tasks.claudeCrons["c046c2c1"]
	cs.mu.Unlock()
	if job.LastFiredAt == 0 {
		t.Fatal("expected fire timestamp on recurring job")
	}

	cs.handleClaudeCronDelete(json.RawMessage(`{"id":"c046c2c1"}`), nil)
	cs.mu.Lock()
	_, ok = cs.tasks.claudeCrons["c046c2c1"]
	cs.mu.Unlock()
	if ok {
		t.Fatal("expected cron delete to remove the job")
	}
}

func TestClaudeCronOneShotFireAndCarry(t *testing.T) {
	cs := &Session{}
	cs.handleClaudeCronCreate(
		json.RawMessage(`{"cron":"0 9 * * *","prompt":"one shot","recurring":false}`),
		json.RawMessage(`{"id":"once1","humanSchedule":"At 9:00","recurring":false}`),
		nil,
	)
	cs.handleClaudeScheduledTaskFire(protocol.ScheduledTaskFireEvent{
		TaskID:   "once1",
		Cron:     "0 9 * * *",
		CronKind: "loop",
		TaskKind: "loop",
	})
	cs.mu.Lock()
	_, ok := cs.tasks.claudeCrons["once1"]
	cs.mu.Unlock()
	if ok {
		t.Fatal("expected one-shot cron to be removed after firing")
	}

	created := time.Now().Add(-time.Minute).UnixMilli()
	cs.handleClaudeSessionCronCarry([]protocol.SessionCronCarryTask{{
		ID:        "carry1",
		Cron:      "*/5 * * * *",
		Prompt:    "carried prompt",
		CreatedAt: created,
		Recurring: true,
	}})
	cs.mu.Lock()
	job, ok := cs.tasks.claudeCrons["carry1"]
	cs.mu.Unlock()
	if !ok || job.Prompt != "carried prompt" || job.CreatedAt != created {
		t.Fatalf("unexpected carried job: %+v ok=%v", job, ok)
	}
}

func TestParseClaudeCronList(t *testing.T) {
	if got := parseClaudeCronList(json.RawMessage(`{"tasks":[{"id":"a","cron":"*/5 * * * *"}]}`)); len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("unexpected tasks result: %+v", got)
	}
	if got := parseClaudeCronList(json.RawMessage(`[{"id":"b","cron":"0 * * * *"}]`)); len(got) != 1 || got[0].ID != "b" {
		t.Fatalf("unexpected array result: %+v", got)
	}
	if got := parseClaudeCronList(json.RawMessage(`not json`)); got != nil {
		t.Fatalf("expected nil for invalid result, got %+v", got)
	}
}

func TestParseClaudeCronTextResults(t *testing.T) {
	created := `Scheduled recurring job c046c2c1 (Every 10 minutes). Next run: Oct 16 11:34pm. Session-only (not written to disk, dies when Claude exits). Auto-expires after 7 days. Use CronDelete to cancel sooner.`
	job, ok := parseClaudeCronCreateText(created)
	if !ok || job.ID != "c046c2c1" || job.HumanSchedule != "Every 10 minutes" || job.Recurring == nil || !*job.Recurring || job.NextFireAt == 0 || job.ExpiresAt == 0 {
		t.Fatalf("unexpected parsed create result: %+v ok=%v", job, ok)
	}

	listed := `c046c2c1 — Every 10 minutes (recurring) [session-only], next run Oct 17 12:49am: Review the interaction design and app implementation …`
	tasks := parseClaudeCronListText(listed)
	if len(tasks) != 1 || tasks[0].ID != "c046c2c1" || tasks[0].HumanSchedule != "Every 10 minutes" ||
		!tasks[0].Recurring || tasks[0].NextFireAt == 0 || !strings.HasPrefix(tasks[0].Prompt, "Review the interaction") {
		t.Fatalf("unexpected parsed list result: %+v", tasks)
	}
}

func TestClaudeLoopWakesFoldIntoOneJob(t *testing.T) {
	cs := &Session{}
	prompt := "review the responsive layout"
	for _, id := range []string{"wake-1", "wake-2", "wake-3"} {
		cs.handleClaudeScheduledTaskFire(protocol.ScheduledTaskFireEvent{
			TaskID:   id,
			Cron:     "7 3 * * *",
			CronKind: "loop",
			TaskKind: "loop",
			Prompt:   prompt,
		})
	}
	cs.mu.Lock()
	jobs := len(cs.tasks.claudeCrons)
	cs.mu.Unlock()
	if jobs != 1 {
		t.Fatalf("expected one logical loop job across wakes, got %d", jobs)
	}
}

func TestClaudeCronExpiryStopsPinning(t *testing.T) {
	cs := &Session{}
	cs.tasks.claudeCrons = map[string]agentproto.ClaudeCronJob{
		"expired": {ID: "expired", CreatedAt: time.Now().Add(-31 * 24 * time.Hour).UnixMilli()},
	}
	if cs.hasActiveClaudeCronLocked() {
		t.Fatal("expected a 31-day-old job without an explicit expiry to stop pinning")
	}
	cs.tasks.claudeCrons = map[string]agentproto.ClaudeCronJob{
		"pinned": {ID: "pinned", CreatedAt: time.Now().Add(-31 * 24 * time.Hour).UnixMilli(), ExpiresAt: time.Now().Add(time.Hour).UnixMilli()},
	}
	if !cs.hasActiveClaudeCronLocked() {
		t.Fatal("expected an unexpired explicit expiry to keep pinning")
	}
}
