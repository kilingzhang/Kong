package main

import (
	"fmt"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	chat "kong/internal/ui/chat"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestFormatAgentWorkDuration(t *testing.T) {
	cases := []struct {
		ms   int64
		want string
	}{
		{0, ""},
		{120, "1s"},
		{59_400, "59s"},
		{60_000, "1m 00s"},
		{743_000, "12m 23s"},
		{3_600_000, "1h 00m"},
		{5_430_000, "1h 30m"},
	}
	for _, tc := range cases {
		if got := chat.FormatAgentWorkDuration(tc.ms); got != tc.want {
			t.Fatalf("formatCodexWorkDuration(%d) = %q, want %q", tc.ms, got, tc.want)
		}
	}
}

func TestFormatAgentSentTime(t *testing.T) {
	now := time.Date(2026, 11, 16, 18, 30, 0, 0, time.Local)
	today := time.Date(2026, 11, 16, 9, 5, 0, 0, time.Local)
	earlier := time.Date(2026, 11, 2, 9, 5, 0, 0, time.Local)
	lastYear := time.Date(2025, 12, 31, 23, 59, 0, 0, time.Local)
	if got := chat.FormatAgentSentTime(today.UnixMilli(), now); got != "09:05" {
		t.Fatalf("same-day time = %q, want 09:05", got)
	}
	if got := chat.FormatAgentSentTime(earlier.UnixMilli(), now); got != "11-02 09:05" {
		t.Fatalf("same-year time = %q, want 11-02 09:05", got)
	}
	if got := chat.FormatAgentSentTime(lastYear.UnixMilli(), now); got != "2025-12-31 23:59" {
		t.Fatalf("prior-year time = %q, want 2025-12-31 23:59", got)
	}
	if got := chat.FormatAgentSentTime(0, now); got != "" {
		t.Fatalf("missing time = %q, want empty", got)
	}
}

func TestAgentTurnWorkedMsFor(t *testing.T) {
	now := time.Now()
	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Status:       "idle",
			ActiveTurnID: "",
			Disclosures: agentchat.SessionDisclosureCore{
				TurnDurationMs: map[string]int64{"t1": 95_000},
			},
		},
	}
	item := &chat.AgentRenderItem{TurnID: "t1", SentAtMs: now.Add(-2 * time.Minute).UnixMilli()}
	if got, live := agentTurnWorkedMsFor(sv, item, now); got != 95_000 || live {
		t.Fatalf("completed turn = (%d, %t), want (95000, false)", got, live)
	}

	sv.Status = "running"
	sv.ActiveTurnID = "t2"
	running := &chat.AgentRenderItem{TurnID: "t2", SentAtMs: now.Add(-3 * time.Second).UnixMilli()}
	if got, live := agentTurnWorkedMsFor(sv, running, now); got < 2_500 || got > 3_500 || !live {
		t.Fatalf("running turn = (%d, %t), want live elapsed near 3000ms", got, live)
	}

	// Mid-turn guidance shares the turn ID; the live clock must count from the
	// message that started the turn, not from the guidance itself.
	sv.Items = []*chat.AgentRenderItem{
		{Kind: "user", TurnID: "t2", SentAtMs: now.Add(-90 * time.Second).UnixMilli()},
		{Kind: "user", TurnID: "t2", Phase: "steer", SentAtMs: now.Add(-10 * time.Second).UnixMilli()},
	}
	steer := &chat.AgentRenderItem{TurnID: "t2", Kind: "user", Phase: "steer", SentAtMs: now.Add(-10 * time.Second).UnixMilli()}
	if got, live := agentTurnWorkedMsFor(sv, steer, now); got < 89_000 || got > 91_000 || !live {
		t.Fatalf("steer item elapsed = (%d, %t), want elapsed from turn start near 90000ms", got, live)
	}

	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Items = []*chat.AgentRenderItem{
		{TurnID: "t3", DurationMs: 1_200},
		{TurnID: "t3", DurationMs: 800},
	}
	fallback := &chat.AgentRenderItem{TurnID: "t3"}
	if got, live := agentTurnWorkedMsFor(sv, fallback, now); got != 2_000 || live {
		t.Fatalf("fallback sum = (%d, %t), want (2000, false)", got, live)
	}

	// Regression: when a live turn's user item was hydrated without SentAtMs (0),
	// fall back to Session.TurnStartedAt so Worked keeps ticking live in sync with
	// the sidebar instead of freezing at the static sum of completed steps.
	sessStartMs := now.Add(-8 * time.Minute).UnixMilli()
	svLiveMissingSent := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Status:       "running",
			ActiveTurnID: "t-live",
			Items: []*chat.AgentRenderItem{
				{ID: "u-live", Kind: "user", TurnID: "t-live", SentAtMs: 0},
				{ID: "c-done", Kind: "command", TurnID: "t-live", DurationMs: 281_000, Completed: true, Status: "completed"},
				{ID: "th-run", Kind: "thought", TurnID: "t-live", Status: "running"},
			},
		},
	}
	sessLive := agentproto.Session{
		Status:        "running",
		TurnStartedAt: &sessStartMs,
	}
	if got, live := chat.AgentUserMetaWorkedMsWithSession(svLiveMissingSent, sessLive, true, svLiveMissingSent.Items[0], now); !live || got < 479_000 || got > 481_000 {
		t.Fatalf("running turn without user SentAtMs = (%d, %t), want live ~480000ms matching TurnStartedAt", got, live)
	}

	// Also keep ticking live across background-task / wakeup-pending windows while
	// sv.Status is idle but Session.HasActiveWork() is still true.
	svBg := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Status:       "idle",
			ActiveTurnID: "",
			Items: []*chat.AgentRenderItem{
				{ID: "u-bg", Kind: "user", TurnID: "t-bg", SentAtMs: 0},
			},
			Disclosures: agentchat.SessionDisclosureCore{
				TurnDurationMs: map[string]int64{"t-bg": 281_000},
			},
		},
	}
	sessBg := agentproto.Session{
		Status:                  "idle",
		BackgroundTaskCount:     0,
		BackgroundWakeupPending: true,
		TurnStartedAt:           &sessStartMs,
	}
	if got, live := chat.AgentUserMetaWorkedMsWithSession(svBg, sessBg, true, svBg.Items[0], now); !live || got < 479_000 || got > 481_000 {
		t.Fatalf("background wakeup pending turn = (%d, %t), want live ~480000ms", got, live)
	}
}

func TestAgentUserMetaWorkedMsForSkipsSteer(t *testing.T) {
	now := time.Now()
	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Status:       "running",
			ActiveTurnID: "t1",
			Items: []*chat.AgentRenderItem{
				{Kind: "user", TurnID: "t1", SentAtMs: now.Add(-60 * time.Second).UnixMilli()},
				{Kind: "user", TurnID: "t1", Phase: "steer", SentAtMs: now.Add(-5 * time.Second).UnixMilli()},
			},
		},
	}
	steer := &chat.AgentRenderItem{Kind: "user", TurnID: "t1", Phase: "steer", SentAtMs: now.Add(-5 * time.Second).UnixMilli()}
	if got, live := agentUserMetaWorkedMsFor(sv, steer, now); got != 0 || live {
		t.Fatalf("steer bubble worked = (%d, %t), want no timer", got, live)
	}
	start := &chat.AgentRenderItem{Kind: "user", TurnID: "t1", SentAtMs: now.Add(-60 * time.Second).UnixMilli()}
	if got, live := agentUserMetaWorkedMsFor(sv, start, now); got < 59_000 || got > 61_000 || !live {
		t.Fatalf("turn start worked = (%d, %t), want live elapsed near 60000ms", got, live)
	}

	// A steer that fell back to starting a fresh turn owns that turn's timer.
	sv.Status = "running"
	sv.ActiveTurnID = "t2"
	freshSteer := &chat.AgentRenderItem{Kind: "user", TurnID: "t2", Phase: "steer", SentAtMs: now.Add(-4 * time.Second).UnixMilli()}
	if got, live := agentUserMetaWorkedMsFor(sv, freshSteer, now); got < 3_500 || got > 4_500 || !live {
		t.Fatalf("steer-owned turn worked = (%d, %t), want live elapsed near 4000ms", got, live)
	}
}

// TestSettledWorkedForCountsTheWallClock checks the settled "Worked for"
// time, counted as T3 Code does: the turn's first work shows the whole
// turn's time, steers included, and work after a steer or an answer runs
// from that point to its end. Adding up step times left out the model's
// thinking between steps, so a reloaded 39-second turn read 12 seconds.
func TestSettledWorkedForCountsTheWallClock(t *testing.T) {
	at := func(s int) int64 { return int64(1_000_000_000 + s*1000) }
	seg := func(turnID string, items ...*chat.AgentRenderItem) chat.AgentTurnSegment {
		return chat.AgentTurnSegment{TurnID: turnID, TraceItems: items}
	}
	view := func(turnMs int64, items ...*chat.AgentRenderItem) *chat.SessionView {
		return &chat.SessionView{SessionCore: agentchat.SessionCore{
			Items:       items,
			Disclosures: agentchat.SessionDisclosureCore{TurnDurationMs: map[string]int64{"t1": turnMs}},
		}}
	}

	// A plain turn: two 6-second steps in a 39-second turn read 39 seconds.
	u1 := &chat.AgentRenderItem{ID: "u1", Kind: "user", TurnID: "t1", SentAtMs: at(0)}
	c1 := &chat.AgentRenderItem{ID: "c1", Kind: "mcp_tool", TurnID: "t1", Completed: true, Status: "completed", StartedAtMs: at(5), CompletedAtMs: at(11), DurationMs: 6000}
	c2 := &chat.AgentRenderItem{ID: "c2", Kind: "mcp_tool", TurnID: "t1", Completed: true, Status: "completed", StartedAtMs: at(20), CompletedAtMs: at(26), DurationMs: 6000}
	a1 := &chat.AgentRenderItem{ID: "a1", Kind: "assistant", Phase: "final_answer", TurnID: "t1", Text: "Done.", Completed: true, Status: "completed", StartedAtMs: at(36), CompletedAtMs: at(39)}
	sv := view(39_000, u1, c1, c2, a1)
	plain := seg("t1", c1, c2)
	plain.AnswerItem = a1
	if got := chat.AnalyzeAgentTurnTrace(sv, plain).TraceDurMs; got != 39_000 {
		t.Fatalf("plain turn worked for %dms, want the turn's 39000ms", got)
	}

	// Work after the answer runs from the answer's end to its own end.
	c3 := &chat.AgentRenderItem{ID: "c3", Kind: "command", TurnID: "t1", Completed: true, Status: "completed", StartedAtMs: at(40), CompletedAtMs: at(42), DurationMs: 2000}
	sv = view(43_000, u1, c1, c2, a1, c3)
	tail := seg("t1", c3)
	tail.IsPostAnswerTail = true
	if got := chat.AnalyzeAgentTurnTrace(sv, tail).TraceDurMs; got != 3_000 {
		t.Fatalf("work after the answer = %dms, want 3000ms from the answer's end", got)
	}

	// A steered turn: the first work shows the whole turn, steer included;
	// the work after the steer runs from the steer to its answer.
	s1 := &chat.AgentRenderItem{ID: "s1", Kind: "user", Phase: "steer", TurnID: "t1", SentAtMs: at(30)}
	c4 := &chat.AgentRenderItem{ID: "c4", Kind: "command", TurnID: "t1", Completed: true, Status: "completed", StartedAtMs: at(34), CompletedAtMs: at(50), DurationMs: 16000}
	a2 := &chat.AgentRenderItem{ID: "a2", Kind: "assistant", Phase: "final_answer", TurnID: "t1", Text: "Done.", Completed: true, Status: "completed", StartedAtMs: at(52), CompletedAtMs: at(55)}
	sv = view(95_000, u1, c1, s1, c4, a2)
	if got := chat.AnalyzeAgentTurnTrace(sv, seg("t1", c1)).TraceDurMs; got != 95_000 {
		t.Fatalf("first work of a steered turn = %dms, want the whole turn's 95000ms", got)
	}
	afterSteer := seg("t1", c4)
	afterSteer.AnswerItem = a2
	if got := chat.AnalyzeAgentTurnTrace(sv, afterSteer).TraceDurMs; got != 25_000 {
		t.Fatalf("work after the steer = %dms, want 25000ms from the steer to the answer", got)
	}

	// A steer before any work stays inside the turn's own span, as T3 folds
	// it: the work after it still shows the whole turn.
	s0 := &chat.AgentRenderItem{ID: "s0", Kind: "user", Phase: "steer", TurnID: "t1", SentAtMs: at(2)}
	sv = view(39_000, u1, s0, c1, c2, a1)
	early := seg("t1", c1, c2)
	early.AnswerItem = a1
	if got := chat.AnalyzeAgentTurnTrace(sv, early).TraceDurMs; got != 39_000 {
		t.Fatalf("work after an early steer = %dms, want the whole turn's 39000ms", got)
	}

	// Without times, the turn's first work still shows the whole turn, steer
	// or not; later work keeps its step times, as does each answer's work
	// after the first.
	bare := &chat.AgentRenderItem{ID: "b1", Kind: "command", TurnID: "t1", Completed: true, Status: "completed", DurationMs: 4000}
	bare2 := &chat.AgentRenderItem{ID: "b2", Kind: "command", TurnID: "t1", Completed: true, Status: "completed", DurationMs: 3000}
	sv = view(95_000, u1, bare, s1, bare2)
	if got := chat.AnalyzeAgentTurnTrace(sv, seg("t1", bare)).TraceDurMs; got != 95_000 {
		t.Fatalf("untimed first work of a steered turn = %dms, want the turn's 95000ms", got)
	}
	if got := chat.AnalyzeAgentTurnTrace(sv, seg("t1", bare2)).TraceDurMs; got != 3_000 {
		t.Fatalf("untimed work after the steer = %dms, want its 3000ms of steps", got)
	}
	mid := &chat.AgentRenderItem{ID: "m1", Kind: "assistant", Phase: "final_answer", TurnID: "t1", Text: "First part done.", Completed: true, Status: "completed"}
	sv = view(95_000, u1, bare, mid, bare2)
	if got := chat.AnalyzeAgentTurnTrace(sv, seg("t1", bare2)).TraceDurMs; got != 3_000 {
		t.Fatalf("untimed work after an answer = %dms, want its 3000ms of steps", got)
	}
	sv = view(95_000, u1, bare)
	if got := chat.AnalyzeAgentTurnTrace(sv, seg("t1", bare)).TraceDurMs; got != 95_000 {
		t.Fatalf("untimed work in a plain turn = %dms, want the turn's 95000ms", got)
	}
}

func TestAgentIsMidTurnSteer(t *testing.T) {
	start := &chat.AgentRenderItem{ID: "u1", Kind: "user", TurnID: "t1"}
	steer := &chat.AgentRenderItem{ID: "u2", Kind: "user", TurnID: "t1", Phase: "steer"}
	sv := &chat.SessionView{SessionCore: agentchat.SessionCore{Items: []*chat.AgentRenderItem{start, steer}}}
	if !chat.AgentIsMidTurnSteer(sv, steer) {
		t.Fatal("guidance folded into a running turn must count as mid-turn")
	}
	if chat.AgentIsMidTurnSteer(sv, start) {
		t.Fatal("the turn's starting message is not mid-turn guidance")
	}
	fresh := &chat.AgentRenderItem{ID: "u3", Kind: "user", TurnID: "t2", Phase: "steer"}
	if chat.AgentIsMidTurnSteer(sv, fresh) {
		t.Fatal("guidance that started its own turn must not count as mid-turn")
	}

	// A steer-phase message can itself start a turn (steer fell back to a new
	// turn); guidance after it still belongs to that turn.
	fallbackStart := &chat.AgentRenderItem{ID: "u4", Kind: "user", TurnID: "t3", Phase: "steer"}
	fallbackSteer := &chat.AgentRenderItem{ID: "u5", Kind: "user", TurnID: "t3", Phase: "steer"}
	sv.Items = []*chat.AgentRenderItem{fallbackStart, fallbackSteer}
	if chat.AgentIsMidTurnSteer(sv, fallbackStart) {
		t.Fatal("the first message of a turn is its start even when phase says steer")
	}
	if !chat.AgentIsMidTurnSteer(sv, fallbackSteer) {
		t.Fatal("later guidance in the same turn must count as mid-turn")
	}

	// Optimistic guidance has no turn ID until the server answers; it already
	// belongs to the running turn and must not start a clock of its own.
	sv.Status = "running"
	pending := &chat.AgentRenderItem{ID: "u6", Kind: "user", Phase: "steer"}
	if !chat.AgentIsMidTurnSteer(sv, pending) {
		t.Fatal("optimistic guidance without a turn ID belongs to the running turn")
	}
	sv.Status = "idle"
	if chat.AgentIsMidTurnSteer(sv, pending) {
		t.Fatal("an unknown-turn steer outside a running turn is not mid-turn")
	}
}

func TestAgentTurnEndMsFor(t *testing.T) {
	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Items: []*chat.AgentRenderItem{
				{ID: "u2", Kind: "user", TurnID: "t2", SentAtMs: 1_000},
				{TurnID: "t2", DurationMs: 500},
			},
			Disclosures: agentchat.SessionDisclosureCore{
				TurnCompletedAtMs: map[string]int64{"t1": 5_000},
				TurnDurationMs:    map[string]int64{"t2": 2_000},
			},
		},
	}
	if got := chat.AgentTurnEndMsFor(sv, &chat.AgentRenderItem{TurnID: "t1"}); got != 5_000 {
		t.Fatalf("recorded completion = %d, want 5000", got)
	}
	if got := chat.AgentTurnEndMsFor(sv, &chat.AgentRenderItem{TurnID: "t2"}); got != 3_000 {
		t.Fatalf("start plus duration = %d, want 3000", got)
	}
	sv.Disclosures.TurnDurationMs = map[string]int64{}
	if got := chat.AgentTurnEndMsFor(sv, &chat.AgentRenderItem{TurnID: "t2"}); got != 1_500 {
		t.Fatalf("start plus summed item duration = %d, want 1500", got)
	}
}

func TestAgentRollbackConfirmHandlesManyFilesLazily(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("rollback-100", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Rollback 100", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	user := &chat.AgentRenderItem{
		ID: "u-100", TurnID: "turn-100", Kind: "user", Text: "change 100 files",
		Status: "completed", Completed: true, SentAtMs: time.Now().UnixMilli(),
	}
	sv.Items = []*chat.AgentRenderItem{user}
	for i := 0; i < 100; i++ {
		sv.Items = append(sv.Items, &chat.AgentRenderItem{
			ID: fmt.Sprintf("fc-%03d", i), TurnID: "turn-100", Kind: "file_change",
			Status: "completed", Completed: true,
			Changes: []agentproto.FileChangeMeta{{
				Path: fmt.Sprintf("/tmp/rollback100/f%03d.go", i), Kind: "update",
				Additions: 1, Deletions: 1, Diff: "@@ -1 +1 @@\n-old\n+new",
			}},
		})
	}
	sv.Status = "idle"
	a.chatCtrl().AgentOpenRollbackConfirm(blkID, sv, user)
	st := &a.chatCtrl().State.MediaModals.RollbackConfirm
	if !st.Open || st.FileCount != 100 || len(st.Files) != 100 {
		t.Fatalf("expected all 100 changed files listed, got open=%v count=%d files=%d", st.Open, st.FileCount, len(st.Files))
	}
	if st.TotalAdditions != 100 || st.TotalDeletions != 100 {
		t.Fatalf("expected totals +100/-100, got +%d/-%d", st.TotalAdditions, st.TotalDeletions)
	}
	for idx, f := range st.Files {
		if f.RowsLoaded || len(f.Rows) != 0 {
			t.Fatalf("file %d parsed its diff before expansion", idx)
		}
	}
	a.invalidateAllWindows()
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "rollback-04-many-files.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}
	// Expanding one file parses only that file's rows.
	st.ExpandedFiles[0] = true
	st.Files[0].RowsLoaded = true
	st.Files[0].Rows = []kit.DiffRow{{Kind: "add", Raw: "+new"}}
	if st.Files[1].RowsLoaded {
		t.Fatalf("expanding one file must not load the others")
	}
}

// While a turn runs, the status row below the reply owns the only live clock:
// neither the first bubble nor mid-turn guidance shows a turn timer. Once the
// turn finishes, exactly one bubble shows the turn's total.
func TestAgentSteerBubbleRunsSingleTurnTimer(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("steer-timer", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Steer timer", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	now := time.Now()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-timer"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-start", TurnID: "turn-timer", Kind: "user", Text: "Start the work",
			Status: "completed", Completed: true, SentAtMs: now.Add(-2 * time.Minute).UnixMilli()},
		{ID: "u-steer", TurnID: "turn-timer", Kind: "user", Phase: "steer", Text: "Also check the sidebar",
			Status: "completed", Completed: true, SentAtMs: now.Add(-10 * time.Second).UnixMilli()},
	}
	a.invalidateAllWindows()
	tt.Frame()

	tx := a.msg()
	workedPrefix := strings.TrimSuffix(tx.AgentTurnWorkedFor("%s"), "%s")
	if workedPrefix == tx.AgentTurnWorkedFor("%s") {
		t.Fatalf("worked label %q does not expose a duration placeholder", tx.AgentTurnWorkedFor("%s"))
	}
	// "Worked " is also a prefix of the tool-group summary "Worked for …";
	// only turn timers count here.
	groupPrefix := strings.TrimSuffix(tx.AgentWorkedFor("%s"), "%s")
	countTurnTimers := func() int {
		worked := 0
		for _, text := range tt.Texts() {
			if groupPrefix != workedPrefix && strings.HasPrefix(text, groupPrefix) {
				continue
			}
			if strings.HasPrefix(text, workedPrefix) {
				worked++
			}
		}
		return worked
	}
	if worked := countTurnTimers(); worked != 0 {
		t.Fatalf("running turn must not show a bubble timer, got %d, texts=%v", worked, tt.Texts())
	}

	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Disclosures.TurnDurationMs = map[string]int64{"turn-timer": 95_000}
	a.invalidateAllWindows()
	tt.Frame()
	if worked := countTurnTimers(); worked != 1 {
		t.Fatalf("finished turn expected exactly one bubble timer, got %d, texts=%v", worked, tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "turn-meta-01-steer-single-timer.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}
}

func TestAgentTurnWorkedMsForCumulativeOrchestratorRelay(t *testing.T) {
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.Local)
	u1 := &chat.AgentRenderItem{ID: "u1", Kind: "user", TurnID: "t1", Text: "Refactor auth", SentAtMs: base.UnixMilli()}
	a1 := &chat.AgentRenderItem{ID: "a1", Kind: "assistant", TurnID: "t1", Text: "Plan ready", Completed: true}
	u2 := &chat.AgentRenderItem{ID: "u2", Kind: "user", TurnID: "t2", Text: "Execute the approved plan and verify your changes.", SentAtMs: base.Add(62 * time.Second).UnixMilli()}
	uSteer := &chat.AgentRenderItem{ID: "u2s", Kind: "user", TurnID: "t2", Phase: "steer", Text: "Keep one button", SentAtMs: base.Add(120 * time.Second).UnixMilli()}
	a2 := &chat.AgentRenderItem{ID: "a2", Kind: "assistant", TurnID: "t2", Text: "Executor done", Completed: true}
	u3 := &chat.AgentRenderItem{ID: "u3", Kind: "user", TurnID: "t3", Text: "Executor handed back for planner review. Reason: steer", SentAtMs: base.Add(245 * time.Second).UnixMilli()}
	a3 := &chat.AgentRenderItem{ID: "a3", Kind: "assistant", TurnID: "t3", Text: "All checks passed", Completed: true}

	// 1) Immediately after t1 finishes and t2 starts (even before u2 enters sv.Items),
	//    u1's live timer keeps counting from u1.SentAtMs without resetting.
	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Status:       "running",
			ActiveTurnID: "t2",
			Items:        []*chat.AgentRenderItem{u1, a1},
			Disclosures: agentchat.SessionDisclosureCore{
				TurnDurationMs:    map[string]int64{"t1": 60_000},
				TurnCompletedAtMs: map[string]int64{"t1": base.Add(60 * time.Second).UnixMilli()},
			},
		},
	}
	nowDuringT2 := base.Add(95 * time.Second)
	if got, live := agentUserMetaWorkedMsFor(sv, u1, nowDuringT2); got != 95_000 || !live {
		t.Fatalf("live before handoff user item = (%d, %t), want (95000, true)", got, live)
	}

	// 2) Once u2 + mid-turn steer are in sv.Items and t2 is still running,
	//    u1 continues counting from base, and the mid-turn steer has no second clock.
	sv.Items = []*chat.AgentRenderItem{u1, a1, u2, uSteer}
	nowDuringSteer := base.Add(150 * time.Second)
	if got, live := agentUserMetaWorkedMsFor(sv, u1, nowDuringSteer); got != 150_000 || !live {
		t.Fatalf("live during executor turn = (%d, %t), want (150000, true)", got, live)
	}
	if got, live := agentUserMetaWorkedMsFor(sv, uSteer, nowDuringSteer); got != 0 || live {
		t.Fatalf("mid-turn steer inside executor turn = (%d, %t), want (0, false)", got, live)
	}

	// 3) After t2 -> t3 completes and settles to idle, u1 reports the full wall-clock
	//    duration from user submission to final relay completion (305s).
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Items = []*chat.AgentRenderItem{u1, a1, u2, uSteer, a2, u3, a3}
	sv.Disclosures.TurnDurationMs["t2"] = 180_000
	sv.Disclosures.TurnCompletedAtMs["t2"] = base.Add(242 * time.Second).UnixMilli()
	sv.Disclosures.TurnDurationMs["t3"] = 60_000
	sv.Disclosures.TurnCompletedAtMs["t3"] = base.Add(305 * time.Second).UnixMilli()

	// Verify both uncached (contentSeq == 0, len <= 8) and cached (contentSeq > 0) paths.
	for _, seq := range []uint64{0, 1} {
		sv.ContentSeq = seq
		if got, live := agentUserMetaWorkedMsFor(sv, u1, base.Add(400*time.Second)); got != 305_000 || live {
			t.Fatalf("settled relay (seq=%d) = (%d, %t), want (305000, false)", seq, got, live)
		}
	}

	// 4) A subsequent real user message t4 starts its own independent turn clock and
	//    does not inflate u1's settled duration.
	u4 := &chat.AgentRenderItem{ID: "u4", Kind: "user", TurnID: "t4", Text: "Next question", SentAtMs: base.Add(500 * time.Second).UnixMilli()}
	sv.Status = "running"
	sv.ActiveTurnID = "t4"
	sv.Items = append(sv.Items, u4)
	sv.ContentSeq++
	nowDuringT4 := base.Add(512 * time.Second)
	if got, live := agentUserMetaWorkedMsFor(sv, u1, nowDuringT4); got != 305_000 || live {
		t.Fatalf("u1 after next user message = (%d, %t), want (305000, false)", got, live)
	}
	if got, live := agentUserMetaWorkedMsFor(sv, u4, nowDuringT4); got != 12_000 || !live {
		t.Fatalf("u4 live timer = (%d, %t), want (12000, true)", got, live)
	}

	// 5) When timestamps are missing (legacy history), fall back to summing all turn durations in the relay.
	svNoTs := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Status: "idle",
			Items: []*chat.AgentRenderItem{
				{ID: "u1", Kind: "user", TurnID: "t1", Text: "Refactor auth"},
				{ID: "u2", Kind: "user", TurnID: "t2", Text: "Execute the approved plan and verify your changes."},
				{ID: "u3", Kind: "user", TurnID: "t3", Text: "Executor handed back for planner review. Reason: done"},
			},
			Disclosures: agentchat.SessionDisclosureCore{
				TurnDurationMs: map[string]int64{
					"t1": 60_000,
					"t2": 180_000,
					"t3": 45_000,
				},
			},
		},
	}
	if got, live := agentUserMetaWorkedMsFor(svNoTs, svNoTs.Items[0], base); got != 285_000 || live {
		t.Fatalf("relay sum without timestamps = (%d, %t), want (285000, false)", got, live)
	}
}

func TestAgentHydrateSeparatesTurnSentAtFromStepStartedAt(t *testing.T) {
	now := time.Now()
	turnStartMs := now.Add(-5 * time.Minute).UnixMilli()
	thoughtStartMs := now.Add(-8 * time.Second).UnixMilli()
	cmdStartMs := now.Add(-12 * time.Second).UnixMilli()

	ht := agentproto.HydrateTurn{
		TurnID:      "turn-live",
		Status:      "inProgress",
		StartedAtMs: turnStartMs,
		Items: []agentproto.TurnItem{
			{ID: "u-1", Kind: "user", Text: "Run build", Status: "completed", StartedAtMs: turnStartMs},
			{ID: "th-1", Kind: "thought", ThoughtText: "Thinking now", Status: "running", StartedAtMs: thoughtStartMs},
			{ID: "cmd-1", Kind: "command", Command: "go test .", Status: "running", StartedAtMs: cmdStartMs},
		},
	}

	uItem := chat.AgentRenderItemFromHydrate(ht, ht.Items[0], ht.Items[0].Text)
	thItem := chat.AgentRenderItemFromHydrate(ht, ht.Items[1], ht.Items[1].Text)
	cmdItem := chat.AgentRenderItemFromHydrate(ht, ht.Items[2], ht.Items[2].Text)

	if uItem.SentAtMs != turnStartMs {
		t.Fatalf("user item SentAtMs = %d, want %d", uItem.SentAtMs, turnStartMs)
	}
	if thItem.SentAtMs != 0 || thItem.StartedAtMs != thoughtStartMs {
		t.Fatalf("thought item timestamps = (SentAtMs=%d, StartedAtMs=%d), want (0, %d)", thItem.SentAtMs, thItem.StartedAtMs, thoughtStartMs)
	}
	if cmdItem.SentAtMs != 0 || cmdItem.StartedAtMs != cmdStartMs {
		t.Fatalf("command item timestamps = (SentAtMs=%d, StartedAtMs=%d), want (0, %d)", cmdItem.SentAtMs, cmdItem.StartedAtMs, cmdStartMs)
	}

	// Verify live step clocks read StartedAtMs (~8s and ~12s), never the 5m turn start time,
	// even if a legacy SentAtMs is also populated on the item.
	thItem.SentAtMs = turnStartMs
	cmdItem.SentAtMs = turnStartMs

	var gotThinkMs, gotGroupMs int64
	tt := ui.NewTester(func(c *ui.Context) {
		thinkGs := &chat.AgentTimelineGroupState{}
		gotThinkMs = chat.AgentLiveThinkingRawElapsedMs(c, thinkGs, thItem.ID, []*chat.AgentRenderItem{thItem})
		groupGs := &chat.AgentTimelineGroupState{}
		gotGroupMs = chat.AgentLiveGroupElapsedMs(c, groupGs, "grp-1", []*chat.AgentRenderItem{cmdItem})
	}, 400, 200)
	tt.Frame()

	if gotThinkMs < 7_000 || gotThinkMs > 9_000 {
		t.Fatalf("agentLiveThinkingRawElapsedMs = %dms, want ~8000ms (must not jump to 5m turn start)", gotThinkMs)
	}
	if gotGroupMs < 11_000 || gotGroupMs > 13_000 {
		t.Fatalf("agentLiveGroupElapsedMs = %dms, want ~12000ms (must not jump to 5m turn start)", gotGroupMs)
	}
}

func TestAgentOutOfTurnEndMsAndMultiTurnWallClockWithoutUserItem(t *testing.T) {
	base := time.Date(2026, 11, 22, 13, 0, 0, 0, time.Local)
	u1 := &chat.AgentRenderItem{ID: "u1", TurnID: "t1", Kind: "user", Text: "Run verification", SentAtMs: base.UnixMilli(), Completed: true}
	a1 := &chat.AgentRenderItem{ID: "a1", TurnID: "t1", Kind: "assistant", Text: "Started background tests.", Completed: true, CompletedAtMs: base.Add(60 * time.Second).UnixMilli()}
	// Out-of-turn wakeup t2 has NO user item and NO sv.turnCompletedAtMs entry;
	// only item CompletedAtMs (or turnStartedAtMs + turnDurationMs) is available.
	a2 := &chat.AgentRenderItem{ID: "a2", TurnID: "t2", Kind: "assistant", Text: "All tests passed.", Completed: true, StartedAtMs: base.Add(240 * time.Second).UnixMilli(), CompletedAtMs: base.Add(300 * time.Second).UnixMilli()}

	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Status: "idle",
			Items:  []*chat.AgentRenderItem{u1, a1, a2},
			Disclosures: agentchat.SessionDisclosureCore{
				TurnStartedAtMs:   map[string]int64{"t1": base.UnixMilli(), "t2": base.Add(240 * time.Second).UnixMilli()},
				TurnDurationMs:    map[string]int64{"t1": 60_000, "t2": 60_000},
				TurnCompletedAtMs: map[string]int64{"t1": base.Add(60 * time.Second).UnixMilli()},
			},
		},
	}

	if endMs := chat.AgentTurnEndMsFor(sv, &chat.AgentRenderItem{TurnID: "t2"}); endMs != base.Add(300*time.Second).UnixMilli() {
		t.Fatalf("agentTurnEndMsFor(t2) = %d, want %d", endMs, base.Add(300*time.Second).UnixMilli())
	}
	// Multi-turn wall-clock duration must include the 180s background wait between t1 and t2 (300s total, not 120s sum).
	if got, live := agentUserMetaWorkedMsFor(sv, u1, base.Add(310*time.Second)); got != 300_000 || live {
		t.Fatalf("multi-turn out-of-turn wall-clock = (%d, %t), want (300000, false)", got, live)
	}
}

func TestAgentOpenRollbackConfirmAndFooterDuringBackgroundWork(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("bg-footer-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "BG Footer Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	startMs := now.Add(-4 * time.Minute).UnixMilli()
	endMs := now.Add(-1 * time.Minute).UnixMilli()
	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].Status = "idle"
			snap.Sessions[i].BackgroundTaskCount = 1
			snap.Sessions[i].TurnStartedAt = &startMs
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	_, chatBlk := a.chatCtrl().EnsureChatTargetInActiveWindow()
	if chatBlk == nil {
		t.Fatal("missing active chat block")
	}

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Disclosures.TurnStartedAtMs["t1"] = startMs
	sv.Disclosures.TurnDurationMs["t1"] = 180_000
	sv.Disclosures.TurnCompletedAtMs["t1"] = endMs
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Text: "Run full suite", Status: "completed", Completed: true, SentAtMs: startMs},
		{ID: "cmd1", TurnID: "t1", Kind: "command", Command: "go test ./...", Status: "running", Completed: false, Background: true, StartedAtMs: startMs + 5000},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Text: "Running tests in background.", Status: "completed", Completed: true, CompletedAtMs: endMs},
	}
	sv.ContentSeq++

	// 1. Rollback confirmation must stay blocked while BackgroundTaskCount > 0.
	a.chatCtrl().AgentOpenRollbackConfirm(chatBlk.ID, sv, sv.Items[0])
	if a.chatCtrl().State.MediaModals.RollbackConfirm.Open {
		t.Fatal("expected agentOpenRollbackConfirm to refuse opening while session has active background work")
	}

	// 2. While BackgroundTaskCount > 0, the latest turn must not prematurely render "Ended …".
	tt.Frame()

	endedLabel := a.msg().AgentTurnEndedAt(chat.FormatAgentSentTime(endMs, tt.Now()))
	if tt.HasText(endedLabel) {
		t.Fatalf("expected %q to be suppressed while BackgroundTaskCount > 0; texts=%v", endedLabel, tt.Texts())
	}

	// 3. Once background work settles, "Ended …" renders cleanly and rollback confirmation can open.
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].BackgroundTaskCount = 0
			a.chatCtrl().State.Index.Sessions[i].BackgroundWakeupPending = false
			a.chatCtrl().State.Index.Sessions[i].TurnStartedAt = nil
		}
	}
	sv.Items[1].Completed = true
	sv.Items[1].Status = "completed"
	sv.Items[1].Background = false
	sv.ContentSeq++
	tt.Frame()

	if !tt.HasText(endedLabel) {
		t.Fatalf("expected %q once background work settled; texts=%v", endedLabel, tt.Texts())
	}
	a.chatCtrl().AgentOpenRollbackConfirm(chatBlk.ID, sv, sv.Items[0])
	if !a.chatCtrl().State.MediaModals.RollbackConfirm.Open {
		t.Fatal("expected agentOpenRollbackConfirm to open once background work settled")
	}
	a.chatCtrl().State.MediaModals.RollbackConfirm.Open = false
}

// codexTurnWorkedMsFor reports the turn's working time: the live elapsed time
// while the turn (or any automatic scheduler continuation of it) runs, the
// total elapsed time across all turns in an automatic scheduler relay once
// complete, or the turn's recorded/summed duration for ordinary single turns.
func agentTurnWorkedMsFor(sv *chat.SessionView, item *chat.AgentRenderItem, now time.Time) (int64, bool) {
	return chat.AgentTurnWorkedMsWithSession(sv, agentproto.Session{}, false, item, now)
}

// codexUserMetaWorkedMsFor reports the working time shown under a user bubble.
// Mid-turn guidance belongs to a turn that already has its timer on the message
// that started it, so guidance bubbles never run a second clock.
func agentUserMetaWorkedMsFor(sv *chat.SessionView, item *chat.AgentRenderItem, now time.Time) (int64, bool) {
	return chat.AgentUserMetaWorkedMsWithSession(sv, agentproto.Session{}, false, item, now)
}
