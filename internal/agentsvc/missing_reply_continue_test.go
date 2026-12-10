//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMissingReplyAutoContinueResumesAndResetsOnReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		mu         sync.Mutex
		statuses   []string
		willCont   []bool
		prompts    []string
		userItems  []agentproto.TurnItem
		recording  atomic.Bool
	)
	svc, err := New(Options{
		StateDir: t.TempDir(),
		Version:  "test",
		OnIndexChanged: func(snap agentproto.IndexSnapshot) {
			if !recording.Load() {
				return
			}
			mu.Lock()
			for _, s := range snap.Sessions {
				statuses = append(statuses, s.Status)
			}
			mu.Unlock()
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if !recording.Load() {
				return
			}
			mu.Lock()
			if ev.Type == "turn_completed" {
				willCont = append(willCont, ev.WillContinue)
			}
			if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Kind == "user" {
				userItems = append(userItems, *ev.Item)
			}
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	drv := &mockHandoffProviderDriver{
		name: agentproto.DriverClaude,
		onStart: func(turnNum int, turnID string, req ProviderTurnRequest, emit func(agentproto.SessionEvent)) {
			mu.Lock()
			prompts = append(prompts, req.Prompt)
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)

			if turnNum == 1 {
				// Simulate 01a25cca: early commentary + command + compaction + trailing thought, no final assistant reply.
				items := []agentproto.TurnItem{
					{ID: "u-1", Kind: "user", Text: req.Prompt, Status: "completed"},
					{ID: "c-1", Kind: "commentary", Phase: "commentary", Text: "先做全局扫描。", Status: "completed"},
					{ID: "cmd-1", Kind: "command", Command: "rg -n RenderAgentMarkdown .", Status: "completed"},
					{ID: "cmp-1", Kind: "compaction", Status: "completed"},
					{ID: "th-1", Kind: "thought", ThoughtSummary: "确认理解，请确认后我开始改。", Status: "completed"},
				}
				emit(agentproto.SessionEvent{
					Type:      "turn_completed",
					SessionID: req.SessionID,
					ThreadID:  "thr-" + req.SessionID,
					TurnID:    turnID,
					Status:    "completed",
					TurnItems: items,
				})
				return
			}

			items := []agentproto.TurnItem{
				{ID: "u-2", Kind: "user", Text: req.Prompt, Status: "completed"},
				{ID: "cmd-2", Kind: "command", Command: "go test ./...", Status: "completed"},
				{ID: "a-2", Kind: "assistant", Text: "已全部改完并验证通过。", Status: "completed"},
			}
			emit(agentproto.SessionEvent{
				Type:      "turn_completed",
				SessionID: req.SessionID,
				ThreadID:  "thr-" + req.SessionID,
				TurnID:    turnID,
				Status:    "completed",
				TurnItems: items,
			})
		},
	}
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("missing-reply-repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	recording.Store(true)
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "全局都扫描下", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.store.FindSession(sess.ID)
		mu.Lock()
		done := ok && cur.Status == "idle" && len(willCont) >= 2
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	gotPrompts := append([]string(nil), prompts...)
	gotCont := append([]bool(nil), willCont...)
	gotStatuses := append([]string(nil), statuses...)
	gotUsers := append([]agentproto.TurnItem(nil), userItems...)
	mu.Unlock()

	if len(gotPrompts) != 2 {
		t.Fatalf("expected 2 turns (initial + 1 auto-continue), got %d (%v)", len(gotPrompts), gotPrompts)
	}
	if !strings.HasPrefix(gotPrompts[1], schedulerContextOpenTag) {
		t.Fatalf("expected continuation prompt wrapped in %q, got %q", schedulerContextOpenTag, gotPrompts[1])
	}
	if !slices.Equal(gotCont, []bool{true, false}) {
		t.Fatalf("expected WillContinue=[true false], got %v", gotCont)
	}
	sawIdleBeforeFinal := false
	for _, st := range gotStatuses {
		if st != "running" {
			sawIdleBeforeFinal = true
		} else if sawIdleBeforeFinal {
			t.Fatalf("expected zero non-running -> running flicker during auto-continue, got %v", gotStatuses)
		}
	}
	for _, u := range gotUsers {
		if strings.Contains(u.Text, "auto-continue") {
			t.Fatalf("continuation prompt leaked into visible user item: %+v", u)
		}
	}

	svc.sched.schedMu.Lock()
	rem := svc.sched.missingReplyContinuesBySess[sess.ID]
	svc.sched.schedMu.Unlock()
	if rem != 0 {
		t.Fatalf("expected missingReplyContinuesBySess reset to 0 after reply, got %d", rem)
	}
}

func TestMissingReplyAutoContinueCapsAtThreeConsecutiveAttempts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		mu       sync.Mutex
		turnCnt  int
		willCont []bool
	)
	svc, err := New(Options{
		StateDir: t.TempDir(),
		Version:  "test",
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.Type != "turn_completed" {
				return
			}
			mu.Lock()
			willCont = append(willCont, ev.WillContinue)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	drv := &mockHandoffProviderDriver{
		name: agentproto.DriverClaude,
		onStart: func(_ int, turnID string, req ProviderTurnRequest, emit func(agentproto.SessionEvent)) {
			mu.Lock()
			turnCnt++
			n := turnCnt
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			emit(agentproto.SessionEvent{
				Type:      "turn_completed",
				SessionID: req.SessionID,
				ThreadID:  "thr-" + req.SessionID,
				TurnID:    turnID,
				Status:    "completed",
				TurnItems: []agentproto.TurnItem{
					{ID: "th-" + turnID, Kind: "thought", ThoughtSummary: "only reasoning #" + string(rune('0'+n)), Status: "completed"},
				},
			})
		},
	}
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("cap-repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "run task", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.store.FindSession(sess.ID)
		mu.Lock()
		done := ok && cur.Status == "idle" && len(willCont) >= 4
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	gotCnt := turnCnt
	gotCont := append([]bool(nil), willCont...)
	willCont = nil
	mu.Unlock()
	if gotCnt != 4 {
		t.Fatalf("expected 4 total turns (1 initial + 3 auto-continues), got %d", gotCnt)
	}
	if !slices.Equal(gotCont, []bool{true, true, true, false}) {
		t.Fatalf("expected WillContinue=[true true true false], got %v", gotCont)
	}

	// A fresh user turn resets the consecutive limit and gets another 3 auto-continues.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "fresh user turn", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatalf("StartTurn fresh: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.store.FindSession(sess.ID)
		mu.Lock()
		done := ok && cur.Status == "idle" && len(willCont) >= 4
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotCnt2 := turnCnt
	gotCont2 := append([]bool(nil), willCont...)
	mu.Unlock()
	if gotCnt2 != 8 || !slices.Equal(gotCont2, []bool{true, true, true, false}) {
		t.Fatalf("expected fresh turn to reset cap to 3 auto-continues, turnCnt=%d willCont=%v", gotCnt2, gotCont2)
	}
}

func TestMissingReplyAutoContinueSkipsEligibleExclusions(t *testing.T) {
	sess := agentproto.Session{ID: "sess-1", Status: "completed"}
	base := TurnOutcome{Status: "completed"}

	// Trailing commentary at the end of a turn is promoted in the UI and counts as a reply.
	if turnHasUserVisibleReply(TurnOutcome{
		Status: "completed",
		TurnItems: []agentproto.TurnItem{
			{Kind: "command", Command: "go vet ."},
			{Kind: "commentary", Phase: "commentary", Text: "All checks passed."},
			{Kind: "compaction"},
		},
	}) != true {
		t.Fatal("expected trailing commentary before compaction to count as user-visible reply")
	}

	// Trailing thought AFTER earlier commentary does NOT count as a user-visible reply.
	if turnHasUserVisibleReply(TurnOutcome{
		Status: "completed",
		TurnItems: []agentproto.TurnItem{
			{Kind: "commentary", Phase: "commentary", Text: "Working on it."},
			{Kind: "command", Command: "go vet ."},
			{Kind: "thought", ThoughtSummary: "Please confirm."},
		},
	}) {
		t.Fatal("expected turn ending in thought after earlier commentary to be treated as missing final reply")
	}

	// Compaction-only, empty, slash commands, restricted answers, user_shell, and non-completed turns must NOT trigger.
	cases := []struct {
		name    string
		outcome TurnOutcome
		want    bool
	}{
		{
			name:    "empty_items",
			outcome: base,
			want:    false,
		},
		{
			name: "compaction_only",
			outcome: TurnOutcome{
				Status:    "completed",
				TurnItems: []agentproto.TurnItem{{Kind: "compaction"}},
			},
			want: false,
		},
		{
			name: "slash_command",
			outcome: TurnOutcome{
				Status:                   "completed",
				SkipMissingReplyContinue: true,
				TurnItems:                []agentproto.TurnItem{{Kind: "thought", ThoughtSummary: "compact"}},
			},
			want: false,
		},
		{
			name: "restricted_answer",
			outcome: TurnOutcome{
				Status:    "completed",
				TurnItems: []agentproto.TurnItem{{Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceAnswerHidden}},
			},
			want: false,
		},
		{
			name: "user_shell",
			outcome: TurnOutcome{
				Status:    "completed",
				TurnItems: []agentproto.TurnItem{{Kind: "command", Source: "user_shell", Command: "git status"}},
			},
			want: false,
		},
		{
			name: "interrupted_thought",
			outcome: TurnOutcome{
				Status:    "interrupted",
				TurnItems: []agentproto.TurnItem{{Kind: "thought", ThoughtSummary: "partial"}},
			},
			want: false,
		},
		{
			name: "thought_only_completed",
			outcome: TurnOutcome{
				Status:    "completed",
				TurnItems: []agentproto.TurnItem{{Kind: "thought", ThoughtSummary: "confirm?"}},
			},
			want: true,
		},
	}
	for _, tc := range cases {
		if got := isEligibleMissingReplyOutcome(&sess, tc.outcome); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
