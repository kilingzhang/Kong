package main

import (
	"image/png"
	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"

	"math"
	"os"

	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func saveSchedulingRenderSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("create snapshot %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode snapshot %s: %v", name, err)
	}
}

func saveUITesterRenderSnapshot(t *testing.T, ut *ui.Tester, name string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ut.Frame()
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("create snapshot %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, ut.Image()); err != nil {
		t.Fatalf("encode snapshot %s: %v", name, err)
	}
}

func TestSchedulingUIDefaultSingleModelUnchanged(t *testing.T) {
	_, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tt.Resize(1200, 760)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	if a.chatCtrl().EffectiveSessionGoal(sv, sess) != nil {
		t.Fatalf("expected nil Goal in default session")
	}
	tx := a.tx()
	if _, found := tt.Find(tx.AgentGoalPauseAction()); found {
		t.Fatalf("expected no Goal banner in default chat")
	}

	saveSchedulingRenderSnapshot(t, tt, "01-default-chat-en")
}

func TestSchedulerEventCardsInTheTimeline(t *testing.T) {
	_, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tt.Resize(1200, 780)
	a.motion = int(kit.MotionOff)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	tx := a.tx()
	seenSlash := map[chat.AgentSlashCmdID]bool{}
	for _, it := range a.chatCtrl().BuildAgentComposerPopupItems(chat.AgentComposerTriggerArgs{Blk: a.wsCtrl().EnsureLayout().Blocks[blkID], Pv: pv, EffModel: "gpt-5.4", ShownEffort: "medium", Tx: tx, Trig: chat.AgentComposerTrigger{Kind: "/", Query: ""}}) {
		seenSlash[it.SlashID] = true
	}
	for _, want := range []chat.AgentSlashCmdID{chat.AgentSlashGoal, chat.AgentSlashHive} {
		if !seenSlash[want] {
			t.Fatalf("expected slash command %q in autocomplete", want)
		}
	}

	stalled := agentproto.SchedulerEventMeta{EventKind: "stall_timeout", Title: "The agent went quiet", Detail: "Nothing came for ten minutes."}
	paused := agentproto.SchedulerEventMeta{Module: "goal", EventKind: "goal_paused", Title: "Goal paused", Detail: "The checks need a decision."}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Refactor scheduling UI cleanly"},
		{ID: "th-1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Analyzing layout."},
		{ID: "se-1", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed", Text: stalled.Title, Output: stalled.Detail, SchedulerEvent: &stalled},
		{ID: "cmd-1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test ./...", Output: "PASS"},
		{ID: "se-2", TurnID: "t1", Kind: "scheduler_event", Completed: true, Status: "completed", Text: paused.Title, Output: paused.Detail, SchedulerEvent: &paused},
		{ID: "a-1", TurnID: "t1", Kind: "assistant", Completed: true, Status: "completed", Text: "Implemented native scheduling UI surfaces."},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()

	groups := chat.BuildAgentTimelineGroups(sv.Items[1 : len(sv.Items)-1])
	if len(groups) != 4 {
		t.Fatalf("expected 4 separate chronological groups (thought, se1, cmd, se2), got %d", len(groups))
	}
	if groups[0].Kind != chat.AgentTimelineThinking || groups[1].Kind != chat.AgentTimelineSchedulerEvent || groups[2].Kind != chat.AgentTimelineTools || groups[3].Kind != chat.AgentTimelineSchedulerEvent {
		t.Fatalf("unexpected group ordering: %+v", groups)
	}

	se1R, ok := tt.Find(stalled.Title)
	if !ok {
		t.Fatalf("expected scheduler_event card header in timeline: %v", tt.Texts())
	}
	if math.Abs(float64(se1R.H-26)) > 2.5 {
		t.Fatalf("expected ~26pt scheduler_event card header height, got %.1f", se1R.H)
	}
	tt.ClickAt(ui.Point{X: se1R.X + se1R.W/2, Y: se1R.Y + se1R.H/2})
	tt.Frame()
	if _, ok := tt.Find(stalled.Detail); !ok {
		t.Fatalf("expected scheduler_event card details after click expand")
	}
	if !tt.HasText(tx.SchedGoalEventPausedTitle()) {
		t.Fatalf("the paused goal has no card: %v", tt.Texts())
	}
	saveSchedulingRenderSnapshot(t, tt, "03-scheduler-event-cards-en")
}

func TestAnEventShowsDirectlyBelowTheSteerMessageBeforeIt(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.Resize(1080, 720)
	a.motion = int(kit.MotionOff)
	a.setLanguage("zh-Hans")

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-exec"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-exec", Kind: "user", Completed: true, Status: "completed", Text: "Fix the discovery service"},
		{ID: "cmd-1", TurnID: "t-exec", Kind: "command", Completed: true, Status: "completed", Command: "go test ./internal/kongd"},
		{ID: "u-steer", TurnID: "t-exec", Kind: "user", Phase: "steer", Completed: true, Status: "completed", Text: "先确认服务异常退出时的注销逻辑"},
		{
			ID: "se-steer", TurnID: "t-exec", Kind: "scheduler_event", Completed: true, Status: "completed",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: "goal", EventKind: "goal_paused",
			},
		},
		{ID: "c-after", TurnID: "t-exec", Kind: "commentary", Phase: "commentary", Completed: true, Status: "completed", Text: "收尾当前测试。"},
		{ID: "cmd-2", TurnID: "t-exec", Kind: "command", Completed: false, Status: "running", Command: "go test ./internal/kongd -run TestDiscovery"},
	}
	sv.ContentSeq++
	tt.Frame()

	steerR, ok := tt.Find("先确认服务异常退出时的注销逻辑")
	if !ok {
		t.Fatalf("expected steer user bubble rendered")
	}
	eventR, ok := tt.Find(a.tx().SchedGoalEventPausedTitle())
	if !ok {
		t.Fatalf("expected the event card rendered in default focused timeline mode")
	}
	afterR, ok := tt.Find("收尾当前测试。")
	if !ok {
		t.Fatalf("expected subsequent commentary rendered")
	}
	if !(steerR.Y < eventR.Y && eventR.Y < afterR.Y) {
		t.Fatalf("expected the event directly below the steer bubble and above later commentary: steerY=%.1f eventY=%.1f afterY=%.1f", steerR.Y, eventR.Y, afterR.Y)
	}
}

func TestSchedulingUIAnimationStyleOffZeroTimers(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h
	tt.Resize(1280, 800)
	a.motion = int(kit.MotionOff)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Goal = &agentproto.GoalState{
		Status:     "active",
		Objective:  "Verify zero idle timers with Animation Style Off",
		MaxTurns:   8,
		UsedTurns:  3,
		MaxTokens:  100000,
		UsedTokens: 32000,
	}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-off", TurnID: "t-off", Kind: "user", Completed: true, Status: "completed", Text: "Run motion-off check"},
		{
			ID: "se-off", TurnID: "t-off", Kind: "scheduler_event", Completed: true, Status: "completed",
			Text: "Goal resumed", Output: "Zero timers expected.",
			SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: "goal", EventKind: "goal_resumed",
				Title: "Goal resumed", Detail: "Zero timers expected.",
			},
		},
		{ID: "a-off", TurnID: "t-off", Kind: "assistant", Completed: true, Status: "completed", Text: "Verified."},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if tt.FrameRequested() {
		t.Fatalf("expected zero active animation timers and zero idle redraws (FramePending==false) when Animation Style is Off")
	}
}
