package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	chat "kong/internal/ui/chat"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func TestAgentMultiAnswerAndPostAnswerDeliverablesNeverSwallowFinalAnswer(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("multi-ans-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Multi Answer Segmentation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Disclosures.TurnDurationMs = map[string]int64{"turn-ma": 14_000}
	sv.Disclosures.TurnCompletedAtMs = map[string]int64{"turn-ma": time.Now().UnixMilli()}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-ma", TurnID: "turn-ma", Kind: "user", Completed: true, Status: "completed", SentAtMs: time.Now().Add(-14 * time.Second).UnixMilli(), Text: "Run two milestones and update plan"},
		{ID: "th-1", TurnID: "turn-ma", Kind: "thought", Completed: true, Status: "completed", ThoughtSummary: "Checking milestone 1"},
		{ID: "cmd-1", TurnID: "turn-ma", Kind: "command", Completed: true, Status: "completed", Command: "go test ./internal/...", DurationMs: 6_000},
		{ID: "ans-1", TurnID: "turn-ma", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "First milestone answer stays visible."},
		{ID: "th-2", TurnID: "turn-ma", Kind: "thought", Completed: true, Status: "completed", ThoughtSummary: "Checking milestone 2"},
		{ID: "cmd-2", TurnID: "turn-ma", Kind: "command", Completed: true, Status: "completed", Command: "go vet .", DurationMs: 8_000},
		{
			ID: "ans-2", TurnID: "turn-ma", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Second milestone answer stays visible.",
			Citations: &agentproto.MemoryCitationMeta{
				Entries:   []agentproto.MemoryCitationEntryMeta{{Path: "MEMORY.md", LineStart: 1, Note: "terminal answer footer"}},
				ThreadIDs: []string{"source-session-id"},
			},
		},
		{ID: "pl-tail", TurnID: "turn-ma", Kind: "plan", Source: "checklist", Completed: true, Status: "completed", Text: "1. [x] Verify both milestones"},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()

	segs := chat.GroupAgentTurnSegments(sv.Items, "")
	if len(segs) != 4 {
		t.Fatalf("len(segs) = %d, want 4 (user, ans-1, ans-2, post-answer tail)", len(segs))
	}
	if segs[1].AnswerItem == nil || segs[1].AnswerItem.ID != "ans-1" {
		t.Fatalf("expected segs[1] answerItem ans-1, got %+v", segs[1].AnswerItem)
	}
	if segs[2].AnswerItem == nil || segs[2].AnswerItem.ID != "ans-2" {
		t.Fatalf("expected segs[2] answerItem ans-2, got %+v", segs[2].AnswerItem)
	}
	if !segs[3].IsPostAnswerTail {
		t.Fatalf("expected segs[3] to be marked isPostAnswerTail")
	}

	for _, want := range []string{
		"First milestone answer stays visible.",
		"Second milestone answer stays visible.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected answer text %q; texts=%v", want, tt.Texts())
		}
	}
	endedCount := 0
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "Ended ") {
			endedCount++
		}
	}
	if endedCount != 1 {
		t.Fatalf("expected exactly one terminal footer for a multi-answer turn, got %d; texts=%v", endedCount, tt.Texts())
	}
	if !tt.HasText("1 memory source") {
		t.Fatalf("expected terminal answer citations in the single footer; texts=%v", tt.Texts())
	}
	click(t, tt, a.tx().AgentCitationsCount(1))
	popup, ok := tt.AccessByRole(ui.RolePopup, a.tx().AgentMemoryCitationsTitle())
	if !ok {
		t.Fatalf("expected memory citation card after clicking the footer; texts=%v", tt.Texts())
	}
	if popup.Bounds.W <= 0 || popup.Bounds.W > 345 {
		t.Fatalf("expected a compact memory citation card; got %+v", popup.Bounds)
	}
	for _, want := range []string{"MEMORY.md", "terminal answer footer", "source-session-id"} {
		if !tt.HasText(want) {
			t.Fatalf("memory citation card does not show %q; texts=%v", want, tt.Texts())
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentCopySessionID()); !ok {
		t.Fatal("unavailable source session has no copy ID action")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, open := tt.AccessByRole(ui.RolePopup, a.tx().AgentMemoryCitationsTitle()); open {
		t.Fatal("Escape did not close the memory citation card")
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "codex-multi-answer-single-footer.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame() // what followed from the change
	if tt.FrameRequested() {
		t.Fatal("expected zero pending frames at rest")
	}
}

func TestAgentContinuationWakeupAndHandoffTurnsMergeIntoSingleDisplayTurn(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("cont-merge-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Continuation Turn Merge", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	base := time.Date(2026, 11, 21, 23, 52, 0, 0, time.Local)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Disclosures.TurnDurationMs = map[string]int64{
		"turn-1": 99_000,
		"turn-2": 30_000,
		"turn-3": 2_000,
		"turn-4": 4_000,
	}
	sv.Disclosures.TurnCompletedAtMs = map[string]int64{
		"turn-1": base.Add(99 * time.Second).UnixMilli(),
		"turn-2": base.Add(150 * time.Second).UnixMilli(),
		"turn-3": base.Add(230 * time.Second).UnixMilli(),
		"turn-4": base.Add(300 * time.Second).UnixMilli(),
	}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", SentAtMs: base.UnixMilli(), Text: "Filter all session warnings in UI"},
		{ID: "cmd-1", TurnID: "turn-1", Kind: "command", Completed: true, Status: "completed", Command: "go vet .", DurationMs: 99_000},
		{ID: "ans-1", TurnID: "turn-1", Kind: "assistant", Completed: true, Status: "completed", Text: "Running background tests now."},
		// Out-of-turn wakeup TurnID without a user item.
		{ID: "cmd-2", TurnID: "turn-2", Kind: "command", Completed: true, Status: "completed", Command: "go test .", DurationMs: 30_000},
		{ID: "ans-2", TurnID: "turn-2", Kind: "assistant", Completed: true, Status: "completed", Text: "Tests passed; checking signing environment."},
		// A turn Goal started, with a hidden prompt.
		{ID: "u-handoff", TurnID: "turn-3", Kind: "user", Completed: true, Status: "completed", SentAtMs: base.Add(220 * time.Second).UnixMilli(), Text: "Continue working on the active goal (turn 2)."},
		{ID: "th-3", TurnID: "turn-3", Kind: "thought", Completed: true, Status: "completed", ThoughtSummary: "Final check", DurationMs: 2_000},
		{ID: "ans-3", TurnID: "turn-3", Kind: "assistant", Completed: true, Status: "completed", Text: "All warnings are now filtered in the UI layer."},
		// Next real user turn starts a separate visual turn.
		{ID: "u2", TurnID: "turn-4", Kind: "user", Completed: true, Status: "completed", SentAtMs: base.Add(296 * time.Second).UnixMilli(), Text: "Follow up question"},
		{ID: "ans-4", TurnID: "turn-4", Kind: "assistant", Completed: true, Status: "completed", Text: "Second turn reply."},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()

	turns := chat.GroupAgentDisplayTurns(chat.GroupAgentTurnSegments(sv.Items, ""))
	if len(turns) != 2 {
		t.Fatalf("len(displayTurns) = %d, want 2 (merged turn-1..3 + turn-4)", len(turns))
	}

	endedCount := 0
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "Ended ") {
			endedCount++
		}
	}
	if endedCount != 2 {
		t.Fatalf("expected 2 Ended footers (one per real user turn), got %d; texts=%v", endedCount, tt.Texts())
	}

	copyBtnCount := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.tx().AgentCopyMessage() {
			copyBtnCount++
		}
	}
	if copyBtnCount != 2 {
		t.Fatalf("expected 2 Copy buttons (one per real user turn), got %d", copyBtnCount)
	}

	ans1Box, ok1 := tt.Find("Running background tests now.")
	work2Box, okW2 := tt.Find("Ran go test .")
	ans2Box, ok2 := tt.Find("Tests passed; checking signing environment.")
	think3Box, okT3 := tt.Find("Thought for 2s")
	if !ok1 || !okW2 || !ok2 || !okT3 {
		t.Fatalf("missing expected continuation nodes: ok1=%v okW2=%v ok2=%v okT3=%v texts=%v", ok1, okW2, ok2, okT3, tt.Texts())
	}
	// Intra-turn spacing between merged segments must stay compact (no 22pt invisible footer + 26pt turn gap).
	if gap1 := work2Box.Y - (ans1Box.Y + ans1Box.H); gap1 >= 60 {
		t.Fatalf("expected compact intra-turn gap between ans-1 and work-2, got %.1f", gap1)
	}
	if gap2 := think3Box.Y - (ans2Box.Y + ans2Box.H); gap2 >= 26 {
		t.Fatalf("expected compact intra-turn gap between ans-2 and think-3, got %.1f", gap2)
	}

	// Rollback confirm from u1 must count real user turns (2: u1 + u2), not raw backend TurnIDs (4).
	_, chatBlk := a.chatCtrl().EnsureChatTargetInActiveWindow()
	if chatBlk == nil {
		t.Fatal("missing active chat block")
	}
	a.chatCtrl().AgentOpenRollbackConfirm(chatBlk.ID, sv, sv.Items[0])
	if !a.chatCtrl().State.MediaModals.RollbackConfirm.Open || a.chatCtrl().State.MediaModals.RollbackConfirm.TurnCount != 2 {
		t.Fatalf("expected rollback confirm turnCount=2 for 2 real user turns (turn-1..3 + turn-4), got open=%v turnCount=%d",
			a.chatCtrl().State.MediaModals.RollbackConfirm.Open, a.chatCtrl().State.MediaModals.RollbackConfirm.TurnCount)
	}
	a.chatCtrl().State.MediaModals.RollbackConfirm.Open = false

	// While a trailing continuation wakeup is still active after an earlier answer,
	// that earlier answer must not prematurely show "Ended …" above the live spinner.
	liveTurns := chat.GroupAgentDisplayTurns(chat.GroupAgentTurnSegments([]*chat.AgentRenderItem{
		sv.Items[0],
		sv.Items[1],
		sv.Items[2],
		{ID: "cmd-live", TurnID: "turn-2", Kind: "command", Completed: false, Status: "running", Command: "go test ."},
	}, "turn-2"))
	if len(liveTurns) != 1 {
		t.Fatalf("expected active continuation to stay in 1 displayTurn, got %d", len(liveTurns))
	}
	if key := chat.AgentTerminalAnswerKey(liveTurns[0]); key != "" {
		t.Fatalf("expected no terminal answer footer while trailing continuation is running, got %q", key)
	}

	// Mid-turn steer sharing TurnID stays inside the turn; a steer that fell back
	// to starting its own TurnID begins a separate visual turn.
	steerTurns := chat.GroupAgentDisplayTurns(chat.GroupAgentTurnSegments([]*chat.AgentRenderItem{
		{ID: "su1", TurnID: "t1", Kind: "user", Completed: true, Text: "Start"},
		{ID: "su2", TurnID: "t1", Kind: "user", Phase: "steer", Completed: true, Text: "Mid-turn steer"},
		{ID: "sa1", TurnID: "t1", Kind: "assistant", Completed: true, Text: "Turn 1 done"},
		{ID: "su3", TurnID: "t2", Kind: "user", Phase: "steer", Completed: true, Text: "Fallback fresh turn"},
		{ID: "sa2", TurnID: "t2", Kind: "assistant", Completed: true, Text: "Turn 2 done"},
	}, ""))
	if len(steerTurns) != 2 {
		t.Fatalf("expected mid-turn steer in t1 and fallback steer in t2 (2 displayTurns), got %d", len(steerTurns))
	}

	tt.Frame() // what followed from the change
	if tt.FrameRequested() {
		t.Fatal("expected zero pending frames at rest")
	}
}

func TestAgentSingleCommentarySettledTurnPromotesToAnswerWithCopyFooter(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("single-comm-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Single Commentary Turn", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-sc", TurnID: "turn-sc", Kind: "user", Completed: true, Status: "completed", Text: "Quick status check"},
		{ID: "cm-sc", TurnID: "turn-sc", Kind: "commentary", Phase: "commentary", Completed: true, Status: "completed", Text: "Everything is clean and up to date."},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()

	if !tt.HasText("Everything is clean and up to date.") {
		t.Fatalf("missing promoted single commentary text; texts=%v", tt.Texts())
	}
	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.tx().AgentCopyMessage()); !hasCopy {
		t.Fatalf("expected Copy footer button on promoted single-commentary turn; texts=%v", tt.Texts())
	}
	tt.Frame() // what followed from the change
	if tt.FrameRequested() {
		t.Fatal("expected zero pending frames at rest")
	}
}

func TestAgentEmptyFinalAnswerItemStartedKeepsTraceLiveUntilFirstDelta(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("live-trace-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Empty Final Answer Start", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-live",
		Type:      "turn_started",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-live",
		ItemID:    "u-live",
		Type:      "item_completed",
		Item:      &agentproto.TurnItem{ID: "u-live", Kind: "user", Status: "completed", Text: "Inspect trace"},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-live",
		ItemID:    "cmd-1",
		Type:      "item_completed",
		Item:      &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Status: "completed", Command: "ls -la", DurationMs: 2_000},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-live",
		ItemID:    "cmd-2",
		Type:      "item_completed",
		Item:      &agentproto.TurnItem{ID: "cmd-2", Kind: "command", Status: "completed", Command: "pwd", DurationMs: 2_000},
	})
	// Empty item_started(final_answer) arrives before the first token delta:
	// trace must stay in live mode rather than collapsing into "Worked for 4s" early.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-live",
		ItemID:    "ans-live",
		Type:      "item_started",
		Status:    "assistant",
		Phase:     "final_answer",
		Item:      &agentproto.TurnItem{ID: "ans-live", Kind: "assistant", Phase: "final_answer", Status: "running"},
	})
	tt.Frame()

	if tt.HasText("Worked for 4s") {
		t.Fatalf("did not expect trace to collapse into Worked for 4s before first answer token arrives; texts=%v", tt.Texts())
	}

	// First token arrives: while prose streams, trace shows past-tense summary ("Ran 2 commands");
	// once answer completes, trace settles cleanly into "Worked for 4s".
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-live",
		ItemID:    "ans-live",
		Type:      "agent_delta",
		Phase:     "final_answer",
		Delta:     "Streaming final answer now.",
	})
	tt.Frame()

	if !tt.HasText("Ran 2 commands") {
		t.Fatalf("expected trace to show past-tense 'Ran 2 commands' while answer prose streams; texts=%v", tt.Texts())
	}
	if !tt.HasText("Streaming final answer now.") {
		t.Fatalf("expected streamed answer text; texts=%v", tt.Texts())
	}

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-live",
		ItemID:    "ans-live",
		Type:      "item_completed",
		Status:    "assistant",
		Phase:     "final_answer",
		Item:      &agentproto.TurnItem{ID: "ans-live", Kind: "assistant", Phase: "final_answer", Status: "completed", Text: "Streaming final answer now."},
	})
	tt.Frame()
	if !tt.HasText("Worked for 4s") {
		t.Fatalf("expected trace to settle into Worked for 4s once answer completes; texts=%v", tt.Texts())
	}
}

func TestAgentCrossTurnDuplicateItemIDsSeqDedupAndTruncatedOverwriteGuard(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("dup-id-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Cross Turn Collision", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true

	// Turn 1 uses ItemID "msg_0".
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 1, SessionID: sess.ID, TurnID: "turn-1", Type: "turn_started"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 2, SessionID: sess.ID, TurnID: "turn-1", ItemID: "msg_0", Type: "item_started", Status: "assistant", Phase: "final_answer",
		Item: &agentproto.TurnItem{ID: "msg_0", Kind: "assistant", Phase: "final_answer", Status: "running"},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 3, SessionID: sess.ID, TurnID: "turn-1", ItemID: "msg_0", Type: "agent_delta", Phase: "final_answer", Delta: "Turn one answer.",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 4, SessionID: sess.ID, TurnID: "turn-1", ItemID: "msg_0", Type: "item_completed", Status: "assistant", Phase: "final_answer",
		Item: &agentproto.TurnItem{ID: "msg_0", Kind: "assistant", Phase: "final_answer", Status: "completed", Text: "Turn one answer."},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 5, SessionID: sess.ID, TurnID: "turn-1", Type: "turn_completed", Status: "completed"})

	// Turn 2 ALSO reuses ItemID "msg_0" (OpenAI-compatible / DeepSeek adapter behavior).
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 6, SessionID: sess.ID, TurnID: "turn-2", Type: "turn_started"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 7, SessionID: sess.ID, TurnID: "turn-2", ItemID: "msg_0", Type: "item_started", Status: "assistant", Phase: "final_answer",
		Item: &agentproto.TurnItem{ID: "msg_0", Kind: "assistant", Phase: "final_answer", Status: "running"},
	})
	fullStreamed := "Turn two full streamed prose: " + strings.Repeat("A", 1024)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 8, SessionID: sess.ID, TurnID: "turn-2", ItemID: "msg_0", Type: "agent_delta", Phase: "final_answer", Delta: fullStreamed,
	})
	// Duplicate replay of Seq 8 must be ignored.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 8, SessionID: sess.ID, TurnID: "turn-2", ItemID: "msg_0", Type: "agent_delta", Phase: "final_answer", Delta: fullStreamed,
	})
	// Server sends truncated item_completed payload: client must keep full streamed prose.
	truncatedServerText := fullStreamed[:120] + "\n… [truncated]\n" + fullStreamed[len(fullStreamed)-80:]
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 9, SessionID: sess.ID, TurnID: "turn-2", ItemID: "msg_0", Type: "item_completed", Status: "assistant", Phase: "final_answer",
		Item: &agentproto.TurnItem{ID: "msg_0", Kind: "assistant", Phase: "final_answer", Status: "completed", Text: truncatedServerText},
	})

	it1 := sv.LookupRenderItem("turn-1", "msg_0")
	it2 := sv.LookupRenderItem("turn-2", "msg_0")
	if it1 == nil || it2 == nil || it1 == it2 {
		t.Fatalf("expected distinct items for (turn-1,msg_0) and (turn-2,msg_0): it1=%p it2=%p", it1, it2)
	}
	if it1.Text != "Turn one answer." {
		t.Fatalf("turn-1 msg_0 text clobbered: got %q", it1.Text)
	}
	if it2.Text != fullStreamed {
		t.Fatalf("turn-2 msg_0 text len=%d, want full streamed len=%d", len(it2.Text), len(fullStreamed))
	}
	if agentchat.ItemKey(it1) == agentchat.ItemKey(it2) {
		t.Fatalf("expected distinct UI keys for cross-turn duplicate item IDs, got %q", agentchat.ItemKey(it1))
	}
}

func TestCodexDeliverablesProtocolMappingsAndAnsweredInputsAnchorCleanly(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("deliverables-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Deliverables & Anchors", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1100, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	// Hydrate two turns plus persisted AnsweredInputs (one scoped to turn-1, one unscoped "").
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		LastSeq: 20,
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:     "turn-1",
				Status:     "completed",
				DurationMs: 5_000,
				Items: []agentproto.TurnItem{
					{
						ID:     "u-1",
						Kind:   "user",
						Status: "completed",
						Text:   "Review @codex_ui.go and @Notion Spec",
						Mentions: []agentproto.MentionInput{
							{Name: "codex_ui.go", Path: "codex_ui.go"},
							{Name: "Notion Spec", Path: "mcp://notion/spec-42"},
						},
					},
					{ID: "ws-open", Kind: "web_search", Source: "open_page", Query: "https://example.com/docs", Status: "completed"},
					{ID: "sh-user", Kind: "command", Source: "user_shell", Command: "git status -sb", Output: "## main", Status: "completed"},
					{ID: "img-1", Kind: "image_gen", Output: "Generated mockup.png", Status: "completed"},
					{ID: "rev-1", Kind: "review_exited", Text: "LGTM, no regressions.", Status: "completed"},
					{
						ID:     "ans-1",
						Kind:   "assistant",
						Phase:  "final_answer",
						Status: "completed",
						Text:   "Completed turn one review.",
						Citations: &agentproto.MemoryCitationMeta{
							Entries: []agentproto.MemoryCitationEntryMeta{
								{Path: "AGENTS.md", LineStart: 10, LineEnd: 18, Note: "MyGo UI invariants"},
							},
						},
					},
				},
			},
			{
				TurnID:     "turn-2",
				Status:     "completed",
				DurationMs: 3_000,
				Items: []agentproto.TurnItem{
					{ID: "u-2", Kind: "user", Status: "completed", Text: "Draft a plan only"},
					{ID: "th-2", Kind: "thought", Status: "completed", ThoughtSummary: "Planning architecture"},
					{ID: "pl-prop", Kind: "plan", Source: "proposed", Status: "completed", Text: "1. Update backend\n2. Update UI"},
				},
			},
		},
		AnsweredInputs: []agentproto.AnsweredInputRecord{
			{
				ID:        "ans-rec-t1",
				TurnID:    "turn-1",
				Questions: []agentproto.PendingQuestion{{ID: "q1", Question: "Target branch?"}},
				Answers:   map[string][]string{"q1": {"main (t1 scoped)"}},
			},
			{
				ID:        "ans-rec-unscoped",
				TurnID:    "",
				Questions: []agentproto.PendingQuestion{{ID: "q2", Question: "Fallback question?"}},
				Answers:   map[string][]string{"q2": {"bottom-anchored answer"}},
			},
		},
	})
	tt.Frame()

	for _, want := range []string{
		"@codex_ui.go",
		"@Notion Spec",
		"Ran shell: git status -sb",
		"Generated image",
		"Finished review mode",
		"1 memory source",
		"Proposed plan",
		"main (t1 scoped)",
		"bottom-anchored answer",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected UI text %q; texts=%v", want, tt.Texts())
		}
	}

	// Verify TurnID == "" answered input renders AFTER Turn 2, while turn-1 scoped card renders ABOVE Turn 1's final answer.
	ans1Node, ok := tt.Find("Completed turn one review.")
	if !ok {
		t.Fatalf("missing turn-1 final answer; texts=%v", tt.Texts())
	}
	u2Node, ok := tt.Find("Draft a plan only")
	if !ok {
		t.Fatalf("missing turn-2 user prompt; texts=%v", tt.Texts())
	}
	t1AnsCard, ok := tt.Find("main (t1 scoped)")
	if !ok {
		t.Fatalf("missing turn-1 answered input card")
	}
	unscopedCard, ok := tt.Find("bottom-anchored answer")
	if !ok {
		t.Fatalf("missing unscoped answered input card")
	}
	if !(t1AnsCard.Y < ans1Node.Y && t1AnsCard.Y < u2Node.Y && unscopedCard.Y > u2Node.Y) {
		t.Fatalf("expected t1 card above turn-1 answer and turn-2 user bubble, and unscoped card below turn-2: t1Y=%.1f ans1Y=%.1f u2Y=%.1f unscopedY=%.1f",
			t1AnsCard.Y, ans1Node.Y, u2Node.Y, unscopedCard.Y)
	}

	// Also unit-check localized step labels for open_page, find_in_page, and hook items.
	tx := a.tx()
	if got := chat.AgentToolStepLabel(tx, h.repoDir, &chat.AgentRenderItem{Kind: "web_search", Source: "open_page", Query: "https://go.dev", Completed: true}); got != "Opened page: https://go.dev" {
		t.Fatalf("open_page label = %q", got)
	}
	if got := chat.AgentToolStepLabel(tx, h.repoDir, &chat.AgentRenderItem{Kind: "web_search", Source: "find_in_page", Query: "SyncMap", Completed: true}); got != "Searched page: SyncMap" {
		t.Fatalf("find_in_page label = %q", got)
	}
	if got := chat.AgentToolStepLabel(tx, h.repoDir, &chat.AgentRenderItem{Kind: "hook", ToolName: "pre-commit", Completed: true}); got != "Ran hook: pre-commit" {
		t.Fatalf("hook label = %q", got)
	}

	tt.Frame() // what followed from the change
	if tt.FrameRequested() {
		t.Fatal("expected zero pending frames at rest")
	}
}

func TestAgentRollbackCrossTurnDuplicateItemIDAndMentionsRestore(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("rollback-dup-id-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Rollback Dup ID", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	_, chatBlk := a.chatCtrl().EnsureChatTargetInActiveWindow()
	if chatBlk == nil {
		t.Fatal("missing active chat block")
	}

	// Both turns reuse ID "msg_0" on their user item, matching real OpenAI Responses item IDs.
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		LastSeq: 12,
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "msg_0", Kind: "user", Status: "completed", Text: "First turn prompt"},
					{
						ID:     "fc_1",
						Kind:   "file_change",
						Status: "completed",
						Changes: []agentproto.FileChangeMeta{
							{Path: "turn1_only.go", Kind: "add", Additions: 10},
						},
					},
					{ID: "ans_1", Kind: "assistant", Status: "completed", Text: "Done turn 1"},
				},
			},
			{
				TurnID: "turn-2",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{
						ID:     "msg_0",
						Kind:   "user",
						Status: "completed",
						Text:   "Second turn checking @server_hub.go",
						Mentions: []agentproto.MentionInput{
							{Name: "server_hub.go", Path: "server_hub.go"},
						},
						Skills: []agentproto.SkillInput{
							{Name: "mygo-maintenance", Path: "/skills/mygo/SKILL.md"},
						},
					},
					{
						ID:     "fc_2",
						Kind:   "file_change",
						Status: "completed",
						Changes: []agentproto.FileChangeMeta{
							{Path: "turn2_only.go", Kind: "update", Additions: 4, Deletions: 1},
						},
					},
					{ID: "ans_2", Kind: "assistant", Status: "completed", Text: "Done turn 2"},
				},
			},
		},
	})
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	turn2User := sv.LookupRenderItem("turn-2", "msg_0")
	if turn2User == nil || turn2User.TurnID != "turn-2" {
		t.Fatalf("expected turn-2 msg_0 item, got %+v", turn2User)
	}
	// Detach pointer identity so codexOpenRollbackConfirm exercises ID + TurnID matching.
	detachedCopy := *turn2User
	a.chatCtrl().AgentOpenRollbackConfirm(chatBlk.ID, sv, &detachedCopy)

	st := &a.chatCtrl().State.MediaModals.RollbackConfirm
	if !st.Open {
		t.Fatal("expected rollback confirm dialog to open")
	}
	if st.TurnCount != 1 {
		t.Fatalf("rollback turnCount = %d, want 1 (must not match turn-1 msg_0)", st.TurnCount)
	}

	a.chatCtrl().AgentRestoreDraft(sess.ID, &st.Restore)
	pv := a.chatCtrl().State.EnsurePaneView(chatBlk.ID)
	if pv.Draft != "Second turn checking @server_hub.go" {
		t.Fatalf("restored draft = %q", pv.Draft)
	}
	if len(pv.Mentions) != 1 || pv.Mentions[0].Name != "server_hub.go" || pv.Mentions[0].Path != "server_hub.go" {
		t.Fatalf("restored mentions = %+v, want server_hub.go mention", pv.Mentions)
	}
	if len(pv.SelectedSkills) != 1 || pv.SelectedSkills[0].Name != "mygo-maintenance" {
		t.Fatalf("restored selectedSkills = %+v, want mygo-maintenance", pv.SelectedSkills)
	}
}

func TestAgentReconnectPreservesLastSeqWithinSameServerEpochAndResetsOnRestart(t *testing.T) {
	a := newApp()
	localSID := "sess-local-epoch"
	remoteSID := "@gpu-box/sess-remote-epoch"

	localSV := a.chatCtrl().State.EnsureSessionView(localSID)
	localSV.Hydration.Hydrated = true
	localSV.LastSeq = 42

	remoteSV := a.chatCtrl().State.EnsureSessionView(remoteSID)
	remoteSV.Hydration.Hydrated = true
	remoteSV.LastSeq = 77

	started := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	epoch1 := kongproto.ServerStatus{InstanceID: "inst-1", PID: 1001, StartedAt: started}
	epoch2 := kongproto.ServerStatus{InstanceID: "inst-2", PID: 2002, StartedAt: started.Add(time.Minute)}
	if !gateway.SameKongdProcessEpoch(epoch1, epoch1) {
		t.Fatal("expected identical InstanceID to match epoch")
	}
	if gateway.SameKongdProcessEpoch(epoch1, epoch2) {
		t.Fatal("expected distinct InstanceID to fail epoch match")
	}

	// Local disconnect + same-epoch reconnect preserves lastSeq and clears needsHydrate for ring replay.
	a.chatCtrl().OnAgentServerDisconnected()
	if localSV.LastSeq != 42 || !localSV.Hydration.NeedsHydrate {
		t.Fatalf("after disconnect: lastSeq=%d needsHydrate=%v, want 42 and true", localSV.LastSeq, localSV.Hydration.NeedsHydrate)
	}
	a.chatCtrl().OnAgentServerConnected(agentproto.IndexSnapshot{}, true)
	if localSV.LastSeq != 42 || localSV.Hydration.NeedsHydrate {
		t.Fatalf("after same-epoch reconnect: lastSeq=%d needsHydrate=%v, want 42 and false", localSV.LastSeq, localSV.Hydration.NeedsHydrate)
	}

	// Local server restart (sameEpoch == false) resets lastSeq and forces full hydrate.
	a.chatCtrl().OnAgentServerDisconnected()
	a.chatCtrl().OnAgentServerConnected(agentproto.IndexSnapshot{}, false)
	if localSV.LastSeq != 0 || !localSV.Hydration.NeedsHydrate {
		t.Fatalf("after restarted server reconnect: lastSeq=%d needsHydrate=%v, want 0 and true", localSV.LastSeq, localSV.Hydration.NeedsHydrate)
	}

	// Local idle historical session (lastSeq == 0) ALSO stays needsHydrate=false on same-epoch reconnect and pane switch.
	idleLocalSID := "sess-local-idle-zero"
	idleLocalSV := a.chatCtrl().State.EnsureSessionView(idleLocalSID)
	idleLocalSV.Hydration.Hydrated = true
	idleLocalSV.LastSeq = 0
	a.chatCtrl().OnAgentServerDisconnected()
	a.chatCtrl().OnAgentServerConnected(agentproto.IndexSnapshot{}, true)
	if idleLocalSV.Hydration.NeedsHydrate {
		t.Fatal("expected hydrated historical session (lastSeq==0) to skip full re-hydrate on same-epoch reconnect")
	}
	a.chatCtrl().State.Attached[idleLocalSID] = true
	a.chatCtrl().SyncAgentAttachments() // detaches idleLocalSID because no pane desires it
	if idleLocalSV.Hydration.NeedsHydrate {
		t.Fatal("expected detaching hydrated historical session (lastSeq==0) on pane switch NOT to force needsHydrate")
	}

	// Remote disconnect + same-epoch reconnect preserves remote lastSeq and clears needsHydrate (even when lastSeq == 0).
	idleRemoteSID := "@gpu-box/sess-remote-idle-zero"
	idleRemoteSV := a.chatCtrl().State.EnsureSessionView(idleRemoteSID)
	idleRemoteSV.Hydration.Hydrated = true
	idleRemoteSV.LastSeq = 0
	a.gwMgr().OnRemoteHostAgentDisconnected("gpu-box")
	if remoteSV.LastSeq != 77 || !remoteSV.Hydration.NeedsHydrate || !idleRemoteSV.Hydration.NeedsHydrate {
		t.Fatalf("after remote disconnect: lastSeq=%d needsHydrate=%v, want 77 and true", remoteSV.LastSeq, remoteSV.Hydration.NeedsHydrate)
	}
	a.gwMgr().ReattachDisconnectedSessionsForServer("gpu-box", true)
	if remoteSV.LastSeq != 77 || remoteSV.Hydration.NeedsHydrate || idleRemoteSV.Hydration.NeedsHydrate {
		t.Fatalf("after same-epoch remote reconnect: remoteNeeds=%v idleRemoteNeeds=%v, want false", remoteSV.Hydration.NeedsHydrate, idleRemoteSV.Hydration.NeedsHydrate)
	}

	// Remote server restart (sameEpoch == false) resets remote lastSeq and forces full hydrate.
	a.gwMgr().OnRemoteHostAgentDisconnected("gpu-box")
	a.gwMgr().ReattachDisconnectedSessionsForServer("gpu-box", false)
	if remoteSV.LastSeq != 0 || !remoteSV.Hydration.NeedsHydrate || !idleRemoteSV.Hydration.NeedsHydrate {
		t.Fatalf("after restarted remote reconnect: lastSeq=%d needsHydrate=%v, want 0 and true", remoteSV.LastSeq, remoteSV.Hydration.NeedsHydrate)
	}

	// Ingress reconnect (sameEpoch == true) must also clear remote peer attachments
	// because peerHub.DetachAllForConn dropped them on the replaced ingress socket,
	// while preserving remote lastSeq for incremental replay.
	remoteSV.LastSeq = 91
	remoteSV.Hydration.NeedsHydrate = false
	a.chatCtrl().State.Attached[remoteSID] = true
	prevRemoteOp := remoteSV.Hydration.AttachOp
	a.chatCtrl().OnAgentServerConnected(agentproto.IndexSnapshot{}, true)
	if a.chatCtrl().State.Attached[remoteSID] {
		t.Fatal("expected ingress reconnect to clear stale remote session attachment")
	}
	if remoteSV.Hydration.AttachOp <= prevRemoteOp {
		t.Fatalf("expected ingress reconnect to bump remote attachOp (prev=%d cur=%d)", prevRemoteOp, remoteSV.Hydration.AttachOp)
	}
	if remoteSV.LastSeq != 91 || remoteSV.Hydration.NeedsHydrate {
		t.Fatalf("expected ingress same-epoch reconnect to preserve remote lastSeq/needsHydrate, got lastSeq=%d needsHydrate=%v", remoteSV.LastSeq, remoteSV.Hydration.NeedsHydrate)
	}
}

// heldTurnGateway never answers the create and turn requests, so the screen can
// be checked while they are in flight. A real answer races those checks: with no
// coding agent installed it fails within milliseconds.
type heldTurnGateway struct {
	gateway.Client
	done <-chan struct{}
}

func (g heldTurnGateway) CallNode(ctx context.Context, nodeID, method string, params any, out any) error {
	if method == "agent.session.create" || method == "agent.turn.start" {
		<-g.done
		runtime.Goexit() // the app must never see a reply
	}
	return g.Client.CallNode(ctx, nodeID, method, params, out)
}

func TestAgentNewSessionSubmitRendersOptimisticTimelineOnFrameZero(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	localState := t.TempDir()
	t.Setenv("KONG_STATE_DIR", localState)

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: localState})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, pErr := daemonctl.ProbeStatus(ctx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	cl, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "test-frame0-new-sess",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	repoDir := t.TempDir()
	var projResp struct {
		Project agentproto.Project       `json:"project"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "FastNewProj", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.OnboardingCompleted = true
	a.server.Cfg = cfg
	a.server.Client = cl
	a.server.Connected = true
	a.server.Gen = 1
	a.gwMgr().SetActiveGateway(heldTurnGateway{Client: gateway.WrapKongdClient(cl), done: t.Context().Done()}, "", "", "local", 0)
	a.gwMgr().ApplyServerState(boot.State)
	a.chatCtrl().ApplyAgentIndex(projResp.Index)
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = projResp.Project.ID
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/usr/bin/true"}

	tt := newTester(t, a)
	var blk *UIBlock
	for _, cand := range a.wsCtrl().EnsureLayout().Blocks {
		if cand != nil && cand.Kind == blockKindAgentChat {
			blk = cand
			break
		}
	}
	if blk == nil {
		t.Fatal("missing chat block")
	}
	blk.SessionID = ""
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.TargetProjectID = projResp.Project.ID
	tt.Frame()

	pv.Draft = "Ship zero-frame New Session UX"
	a.chatCtrl().CreateAndSubmitAgentTurn(chat.AgentTurnSubmitRequest{
		ProjectID:   projResp.Project.ID,
		BlockID:     blk.ID,
		Prompt:      "Ship zero-frame New Session UX",
		SandboxMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if !pv.Creating.CreatingSession || pv.Creating.CreatingSessionView == nil || pv.Creating.CreatingOptItem == nil {
		t.Fatalf("expected optimistic creatingSessionView on submit, got creating=%v view=%v opt=%v", pv.Creating.CreatingSession, pv.Creating.CreatingSessionView, pv.Creating.CreatingOptItem)
	}
	optKey := pv.Creating.CreatingOptItem.UIKey

	tt.Frame()
	if !tt.HasText("Ship zero-frame New Session UX") {
		t.Fatalf("Frame 0 missing optimistic user prompt bubble; texts=%v", tt.Texts())
	}
	if !tt.HasText("Working") {
		t.Fatalf("Frame 0 missing immediate Working trace; texts=%v", tt.Texts())
	}

	// Now simulate the atomic codex.session.create(attach=true) completion and verify automatic handoff without resetting state.
	var createdOut struct {
		Session  agentproto.Session       `json:"session"`
		Index    agentproto.IndexSnapshot `json:"index"`
		Attached bool                     `json:"attached"`
		LastSeq  uint64                   `json:"last_seq"`
	}
	if err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id": projResp.Project.ID,
		"title":      "Zero Frame",
		"attach":     true,
	}, &createdOut); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	handed := pv.Creating.CreatingOptItem
	pv.Creating.CreatingSession = false
	pv.Creating.CreatingOptItem = nil
	pv.Creating.CreatingSessionView = nil
	a.bindCreatedAgentSessionAndSubmitTurnWithAttach(
		projResp.Project.ID, blk.ID, "Ship zero-frame New Session UX", "", "", agentproto.RuntimeModeWorkspaceWrite, "",
		nil, nil, nil, nil, createdOut.Session, createdOut.Index, createdOut.Attached, createdOut.LastSeq, handed,
	)

	sv := a.chatCtrl().State.EnsureSessionView(createdOut.Session.ID)
	if !a.chatCtrl().State.Attached[createdOut.Session.ID] || sv.Hydration.AttachInFlight {
		t.Fatalf("expected atomic create(attach=true) to mark session attached without firing codexAttachSession, attached=%v attachInFlight=%v",
			a.chatCtrl().State.Attached[createdOut.Session.ID], sv.Hydration.AttachInFlight)
	}
	if len(sv.Items) != 1 || sv.Items[0].UIKey != optKey {
		t.Fatalf("expected exact same optimistic user item (%q) handed off to created session, got items=%+v", optKey, sv.Items)
	}
	tt.Frame()
	if !tt.HasText("Ship zero-frame New Session UX") || !tt.HasText("Working") {
		t.Fatalf("post-bind frame lost user prompt or Working trace; texts=%v", tt.Texts())
	}
}

func TestAgentRemoteAttachmentDeduplicationExperimentalSyncAndImageThumb(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	localState := t.TempDir()
	remoteState := t.TempDir()
	t.Setenv("KONG_STATE_DIR", localState)

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: remoteState})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, pErr := daemonctl.ProbeStatus(ctx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	remoteClient, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "test-remote-sync",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect remote server: %v", err)
	}
	defer remoteClient.Close(ctx)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{Running: true, HostID: "local-mac-host"}
	rec := kongproto.HostRecord{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"unix://" + cfg.SocketPath}}
	remoteStatus := boot.ServerStatus
	remoteStatus.HostID = "remote-linux-host"
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{rec}
	a.gw.Nodes["gpu-box"] = &meshNodeState{ServerConnState: serverConnState{
		Record:    rec,
		Client:    remoteClient,
		Connected: true,
		LinkPath:  "ssh",
		Status:    remoteStatus,
	}}
	a.gw.Mu.Unlock()

	// 1. Toggling PromptSuggestions only writes the local server; connected
	// remote hosts keep their own device-local experimental settings.
	a.prefs.Developer.PromptSuggestions = true
	a.chatCtrl().SyncAgentExperimentalSettings()
	time.Sleep(200 * time.Millisecond)
	var remoteExp agentproto.ExperimentalState
	if err := remoteClient.Call(ctx, "agent.experimental.status", nil, &remoteExp); err != nil {
		t.Fatalf("agent.experimental.status: %v", err)
	}
	if remoteExp.Config.PromptSuggestions {
		t.Fatal("toggling local PromptSuggestions must not overwrite remote host experimental settings")
	}

	// 2. Normalizing an attached local PNG puts it in BOTH media and attachments; staging must upload once.
	var pngBuf bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.NRGBA{R: 20, G: 140, B: 220, A: 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	localSrcDir := t.TempDir()
	localImg := filepath.Join(localSrcDir, "chart.png")
	if err := os.WriteFile(localImg, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	normMedia, normAtts := chat.AgentNormalizeMediaAndAttachments(nil, []string{localImg})
	rawPrompt := citation.ExpandForProvider("check " + citation.Serialize(citation.Citation{
		Version: citation.Version, Path: localImg, MediaKind: agentproto.MediaKindLocalImage, Name: "chart.png",
	}))
	stagedPrompt, stagedAtts, stagedMedia, err := a.gwMgr().StageRemoteTurnAttachments(ctx, "gpu-box", rawPrompt, normAtts, normMedia)
	if err != nil {
		t.Fatalf("stageRemoteTurnAttachments: %v", err)
	}
	if len(stagedAtts) != 1 || len(stagedMedia) != 1 {
		t.Fatalf("expected 1 staged att and 1 staged media, got %+v / %+v", stagedAtts, stagedMedia)
	}
	if stagedAtts[0] != stagedMedia[0].Path {
		t.Fatalf("expected single deduplicated remote upload path, got att=%q vs media=%q", stagedAtts[0], stagedMedia[0].Path)
	}
	if strings.Contains(stagedPrompt, localImg) || !strings.Contains(stagedPrompt, stagedAtts[0]) {
		t.Fatalf("expected prompt citation path rewritten to %q without %q, got %q", stagedAtts[0], localImg, stagedPrompt)
	}

	// 3. Remove the local copy and verify codexLoadImageThumbForServer loads a remote-only image via FSRead.
	remoteOnlyDir := t.TempDir()
	remoteOnlyPath := filepath.Join(remoteOnlyDir, "remote_gen.png")
	if err := os.WriteFile(remoteOnlyPath, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	// Because HostIDs differ, shouldUseRemoteFS("gpu-box") routes through remoteClient.FSRead.
	waitUntil(t, 2*time.Second, func() bool {
		entry := a.toolCards().LoadImageThumbForServer("gpu-box", remoteOnlyPath)
		return entry != nil && entry.Loaded && entry.OK
	})
}

func TestAgentTracePolishPinnedShortThreadAndPostWorkWorking(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.collapsed = true
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Trace-Polish", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Trace Polish", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(936, 798)
	tt.SetDark(false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true

	// Turn 1: short completed turn with 2 commands.
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-1", Kind: "user", Completed: true, Status: "completed", Text: "Check repo"},
		{ID: "c-1", TurnID: "t-1", Kind: "command", Completed: true, Status: "completed", Command: "git status --short", Output: "M agent_ui.go", DurationMs: 1200},
		{ID: "c-2", TurnID: "t-1", Kind: "command", Completed: true, Status: "completed", Command: "git log -n 2 --oneline", Output: "abc1234 head", DurationMs: 1400},
		{ID: "a-1", TurnID: "t-1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Repo checked."},
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	// Single turn must not create an artificial scrollbar.
	if pv.Scroll.MaxY() > 1 {
		t.Fatalf("expected single short turn to fit without artificial scroll, maxY=%.1f", pv.Scroll.MaxY())
	}

	// Clicking Worked for on a short thread (MaxY <= 1) must not strand pinnedBottom=false.
	click(t, tt, "Worked for 3s · 2 steps")
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	tt.Frame()
	if !pv.Follows() {
		t.Fatalf("expected pinnedBottom to stay true when thread fits in viewport (MaxY=%.1f)", pv.Scroll.MaxY())
	}

	// In default focused mode the live row says "Working · 2 steps" between
	// tools without a separate trailing Working row; expanding reveals history below.
	sv.Status = "running"
	sv.ActiveTurnID = "t-2"
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "u-2", TurnID: "t-2", Kind: "user", Completed: true, Status: "completed", Text: "Run two more"},
		&chat.AgentRenderItem{ID: "c-3", TurnID: "t-2", Kind: "command", Completed: true, Status: "completed", Command: "pwd", Output: "/tmp", DurationMs: 1000},
		&chat.AgentRenderItem{ID: "c-4", TurnID: "t-2", Kind: "command", Completed: true, Status: "completed", Command: "ls", Output: "a.go", DurationMs: 1000},
	)
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	workingCount := 0
	for _, s := range tt.Texts() {
		if s == "Working" {
			workingCount++
		}
	}
	if workingCount != 1 {
		t.Fatalf("expected single Working main focus row between completed tools, got %d; texts=%v", workingCount, tt.Texts())
	}
	if hasAccessContaining(tt, "Ran pwd") {
		t.Fatalf("expected completed tools folded in default focused mode; texts=%v", tt.Texts())
	}
	// Latest turn on 2+ turn conversation creates viewport stage height for natural downward growth.
	if pv.Scroll.MaxY() <= 1 {
		t.Fatalf("expected Turn 2+ viewport stage anchoring to create scrollable headroom, maxY=%.1f", pv.Scroll.MaxY())
	}
	if pv.Reading.Held == "" || !pv.Follows() || pv.Scroll.Y() < pv.Scroll.MaxY()-2 {
		t.Fatalf("expected Turn 2's message held at the top of its stage, y=%.1f maxY=%.1f", pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	// Expand Turn 2's history below the single Working row: still only one Working row, with Ran pwd below it.
	click(t, tt, "Working · 2 steps")
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	tt.Frame()
	if !hasAccessContaining(tt, "Ran pwd") || !hasAccessContaining(tt, "Ran ls") {
		t.Fatalf("expanding focused history did not reveal Ran pwd/Ran ls; texts=%v", tt.Texts())
	}
	workingCount = 0
	for _, s := range tt.Texts() {
		if s == "Working" {
			workingCount++
		}
	}
	if workingCount != 1 {
		t.Fatalf("expanding history must keep the single Working row, got %d; texts=%v", workingCount, tt.Texts())
	}
}

func TestBindCreatedSessionWithAtomicInitialTurnAvoidsDuplicateSendAndDuplicateUserItem(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.OnboardingCompleted = true

	proj := agentproto.Project{ID: "proj-atomic", Name: "Kong", RootPath: t.TempDir()}
	sess := agentproto.Session{
		ID:        "sess-atomic-1",
		ProjectID: proj.ID,
		Title:     "Atomic Title",
		Status:    "running",
	}
	snap := agentproto.IndexSnapshot{
		Projects: []agentproto.Project{proj},
		Sessions: []agentproto.Session{sess},
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{proj}})

	var blk *UIBlock
	for _, cand := range a.wsCtrl().EnsureLayout().Blocks {
		if cand != nil && cand.Kind == blockKindAgentChat {
			blk = cand
			break
		}
	}
	if blk == nil {
		t.Fatal("missing chat block")
	}
	blk.SessionID = ""

	// Case 1: Live events have not arrived yet -> handed optimistic item is placed
	// into sv with startedTurnID and no duplicate turn.start RPC is needed.
	opt := a.chatCtrl().NewOptimisticAgentUserItem("Atomic prompt", "Atomic prompt", nil, nil, nil, nil)
	a.chatCtrl().BindCreatedAgentSession(
		chat.AgentTurnSubmitRequest{ProjectID: proj.ID, BlockID: blk.ID, Prompt: "Atomic prompt", SandboxMode: agentproto.RuntimeModeFullAccess},
		chat.AgentCreatedSessionBind{Session: sess, Index: &snap, AlreadyAttached: true, PrebuiltOpt: opt, TurnStarted: true, StartedTurnID: "turn-atomic-1"},
	)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	if blk.SessionID != sess.ID {
		t.Fatalf("expected block bound to %q, got %q", sess.ID, blk.SessionID)
	}
	if sv.ActiveTurnID != "turn-atomic-1" || sv.Status != "running" {
		t.Fatalf("expected activeTurnID=turn-atomic-1 status=running, got turn=%q status=%q", sv.ActiveTurnID, sv.Status)
	}
	if len(sv.Items) != 1 || sv.Items[0].UIKey != opt.UIKey || sv.Items[0].TurnID != "turn-atomic-1" {
		t.Fatalf("expected single handed optimistic user item bound to turn-atomic-1, got %+v", sv.Items)
	}

	// Case 2: Server user item already arrived via live WebSocket event before
	// the RPC response callback ran -> do NOT append a duplicate optimistic item.
	sess2 := agentproto.Session{ID: "sess-atomic-2", ProjectID: proj.ID, Title: "Atomic Live", Status: "running"}
	snap2 := agentproto.IndexSnapshot{Projects: []agentproto.Project{proj}, Sessions: []agentproto.Session{sess, sess2}}
	blk.SessionID = ""
	sv2 := a.chatCtrl().State.EnsureSessionView(sess2.ID)
	sv2.Items = append(sv2.Items, &chat.AgentRenderItem{
		ID:        "srv-user-1",
		TurnID:    "turn-atomic-2",
		Kind:      "user",
		Text:      "Atomic prompt 2",
		Status:    "completed",
		Completed: true,
	})
	opt2 := a.chatCtrl().NewOptimisticAgentUserItem("Atomic prompt 2", "Atomic prompt 2", nil, nil, nil, nil)
	a.chatCtrl().BindCreatedAgentSession(
		chat.AgentTurnSubmitRequest{ProjectID: proj.ID, BlockID: blk.ID, Prompt: "Atomic prompt 2", SandboxMode: agentproto.RuntimeModeFullAccess},
		chat.AgentCreatedSessionBind{Session: sess2, Index: &snap2, AlreadyAttached: true, PrebuiltOpt: opt2, TurnStarted: true, StartedTurnID: "turn-atomic-2"},
	)
	if len(sv2.Items) != 1 || sv2.Items[0].ID != "srv-user-1" {
		t.Fatalf("expected existing server user item preserved without duplicate optimistic row, got %+v", sv2.Items)
	}
}

func TestAnsweredUserInputTimelineChronologicalPlacement(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("ask-timeline-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Ask Timeline Chronology", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1100, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tx := a.tx()

	// 1. Multi-step interleaving + Claude AskUserQuestion deduplication:
	//    cmd1 -> raw AskUserQuestion mcp_tool (deduped) + answered_input -> cmd2 -> final answer.
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		LastSeq: 10,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-interleave",
			Status: "completed",
			Items: []agentproto.TurnItem{
				{ID: "u-int", Kind: "user", Status: "completed", Text: "Deploy with confirmation"},
				{ID: "cmd-before", Kind: "command", Status: "completed", Command: "echo pre-check", Output: "ok"},
				{ID: "toolu_ask_1", Kind: "mcp_tool", ToolName: "AskUserQuestion", Status: "completed"},
				{
					ID:     agentproto.AnsweredInputTurnItemID("req-int-1"),
					Kind:   agentproto.TurnItemKindAnsweredInput,
					Status: "completed",
					AnsweredInput: &agentproto.AnsweredInputRecord{
						ID:        "req-int-1",
						TurnID:    "turn-interleave",
						ItemID:    "toolu_ask_1",
						Questions: []agentproto.PendingQuestion{{ID: "q1", Question: "Confirm target env?"}},
						Answers:   map[string][]string{"q1": {"Staging cluster"}},
					},
				},
				{ID: "cmd-after", Kind: "command", Status: "completed", Command: "echo post-deploy", Output: "done"},
				{ID: "ans-int", Kind: "assistant", Phase: "final_answer", Status: "completed", Text: "Deployment finished on Staging."},
			},
		}},
	})
	tt.Frame()

	if tt.HasText(tx.AgentToolMcpCall("AskUserQuestion")) {
		t.Fatalf("expected raw AskUserQuestion mcp_tool step suppressed when covered by answered_input, texts=%v", tt.Texts())
	}
	cmd1Node, ok1 := tt.Find("Ran echo pre-check")
	cardNode, ok2 := tt.Find("Staging cluster")
	cmd2Node, ok3 := tt.Find("Ran echo post-deploy")
	ansNode, ok4 := tt.Find("Deployment finished on Staging.")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("missing interleaved nodes (cmd1=%v card=%v cmd2=%v ans=%v), texts=%v", ok1, ok2, ok3, ok4, tt.Texts())
	}
	if !(cmd1Node.Y < cardNode.Y && cardNode.Y < cmd2Node.Y && cmd2Node.Y < ansNode.Y) {
		t.Fatalf("expected cmd1 < card < cmd2 < answer, got cmd1Y=%.1f cardY=%.1f cmd2Y=%.1f ansY=%.1f",
			cmd1Node.Y, cardNode.Y, cmd2Node.Y, ansNode.Y)
	}
	count := 0
	for _, s := range tt.Texts() {
		if s == "Staging cluster" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected single answered card, found %d", count)
	}

	// 2. Default focused mode: live running turn keeps answered card inline above live working tool.
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.ActiveTurnID = "turn-min-live"
	sv.Status = "running"
	sv.Disclosures.AnsweredUserInputs = nil
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-min", TurnID: "turn-min-live", Kind: "user", Completed: true, Status: "completed", Text: "Run focused flow"},
		{ID: "th-min", TurnID: "turn-min-live", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Thinking before question."},
		{
			ID:        agentproto.AnsweredInputTurnItemID("req-min-1"),
			TurnID:    "turn-min-live",
			Kind:      agentproto.TurnItemKindAnsweredInput,
			Completed: true,
			Status:    "completed",
			AnsweredInput: &agentproto.AnsweredInputRecord{
				ID:        "req-min-1",
				TurnID:    "turn-min-live",
				Questions: []agentproto.PendingQuestion{{ID: "q1", Question: "Focused mode choice?"}},
				Answers:   map[string][]string{"q1": {"Full preset"}},
			},
		},
		{ID: "cmd-live", TurnID: "turn-min-live", Kind: "command", Completed: false, Status: "running", Command: "go test ./...", StartedAtMs: tt.Now().UnixMilli()},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	liveCard, okCard := tt.Find("Full preset")
	liveCmd, okLive := tt.Find(tx.AgentToolRunningCommand("go test ./..."))
	if !okCard || !okLive {
		t.Fatalf("expected answered card and live command in focused mode (card=%v live=%v), texts=%v", okCard, okLive, tt.Texts())
	}
	if !(liveCard.Y < liveCmd.Y) {
		t.Fatalf("expected answered card above live running tool in focused mode, got cardY=%.1f liveY=%.1f", liveCard.Y, liveCmd.Y)
	}

	// Settle focused turn with final answer -> card stays above final answer.
	sv.ActiveTurnID = ""
	sv.Status = "idle"
	sv.Items[3].Completed = true
	sv.Items[3].Status = "completed"
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "ans-min", TurnID: "turn-min-live", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
		Text: "Focused turn settled.",
	})
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	settledCard, okCard := tt.Find("Full preset")
	settledAns, okAns := tt.Find("Focused turn settled.")
	if !okCard || !okAns || !(settledCard.Y < settledAns.Y) {
		t.Fatalf("expected settled focused card above final answer, card=%v(%.1f) ans=%v(%.1f)", okCard, settledCard.Y, okAns, settledAns.Y)
	}
}

func TestAnsweredUserInputTruncatedOlderTurnDoesNotStickToBottom(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("ask-truncated-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Truncated History Ask", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1100, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	// Hydrate a budget-trimmed session where turn-0 was truncated out,
	// while AnsweredInputs still includes turn-0's resolved prompt.
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session:   sess,
		LastSeq:   50,
		Truncated: true,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-14",
			Status: "completed",
			Items: []agentproto.TurnItem{
				{ID: "u-14", Kind: "user", Status: "completed", Text: "Verify CloudKit sync"},
				{ID: "ans-14", Kind: "assistant", Phase: "final_answer", Status: "completed", Text: "CloudKit sync verified on device."},
			},
		}},
		AnsweredInputs: []agentproto.AnsweredInputRecord{{
			ID:        "req-turn-0",
			TurnID:    "turn-0",
			ItemID:    "toolu-turn-0",
			AtMs:      1700000000000,
			Questions: []agentproto.PendingQuestion{{ID: "q1", Header: "MyGo push", Question: "Push MyGo commit now?"}},
			Answers:   map[string][]string{"q1": {"Push and update go.mod"}},
		}},
	})
	tt.Frame()

	if !tt.HasText("CloudKit sync verified on device.") {
		t.Fatalf("expected latest turn answer visible, texts=%v", tt.Texts())
	}
	if tt.HasText("Push MyGo commit now?") || tt.HasText("Push and update go.mod") {
		t.Fatalf("answered question from truncated older turn-0 must not render at bottom of turn-14, texts=%v", tt.Texts())
	}

	// Once turn-0 is loaded into history, the answered card appears inline inside turn-0 above turn-14.
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	older := []*chat.AgentRenderItem{
		{ID: "u-0", TurnID: "turn-0", Kind: "user", Completed: true, Status: "completed", Text: "Fix iOS magnifier"},
		{ID: "ans-0", TurnID: "turn-0", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Pushed MyGo magnifier fix."},
	}
	sv.Items = append(older, sv.Items...)
	sv.Truncated = false
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	cardNode, okCard := tt.Find("Push and update go.mod")
	oldAnsNode, okOld := tt.Find("Pushed MyGo magnifier fix.")
	newPromptNode, okNew := tt.Find("Verify CloudKit sync")
	if !okCard || !okOld || !okNew {
		t.Fatalf("expected turn-0 card inline after loading older history (card=%v oldAns=%v newPrompt=%v), texts=%v", okCard, okOld, okNew, tt.Texts())
	}
	if !(cardNode.Y < oldAnsNode.Y && oldAnsNode.Y < newPromptNode.Y) {
		t.Fatalf("expected turn-0 card < turn-0 answer < turn-14 prompt, got cardY=%.1f oldAnsY=%.1f newPromptY=%.1f", cardNode.Y, oldAnsNode.Y, newPromptNode.Y)
	}
}
