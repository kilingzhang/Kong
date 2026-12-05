package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/testpreview"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func TestMinimalStreamSwitchChangesCurrentTimeline(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Timeline", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Check the build", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "running", "build"
	const earlier = "I’ll check the package first."
	const latest = "The package builds. I’ll run the checks."
	sv.Items = []*chat.AgentRenderItem{
		{ID: "user", TurnID: "build", Kind: "user", Completed: true, Text: "Check the build and tests."},
		{ID: "note1", TurnID: "build", Kind: "assistant", Completed: true, Text: earlier},
		{ID: "build", TurnID: "build", Kind: "command", Completed: true, Command: "go build ."},
		{ID: "note2", TurnID: "build", Kind: "assistant", Completed: true, Text: latest},
		{ID: "vet", TurnID: "build", Kind: "command", Completed: true, Command: "go vet .", Output: "Static checks passed."},
		{ID: "test", TurnID: "build", Kind: "command", Status: "running", Command: "go test ."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	a.settingsCtrl().Nav.Selected = settingsui.CategoryIndex("sessions")
	a.settingsCtrl().NavigateSubpage("sessions_advanced")
	settings := testpreview.NewTester(t, a.settingsView, 900, 700)
	toggle := func() {
		t.Helper()
		sw, ok := settings.AccessByRole(ui.RoleSwitch, a.msg().ExperimentalMinimalStreamTitle())
		if !ok {
			t.Fatal("missing minimal timeline switch in session settings")
		}
		settings.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
		settings.Frame()
		tt.Frame() // No new session event or reload.
	}
	checkFull := func() {
		t.Helper()
		var prevY float32
		for _, label := range []string{earlier, "Ran go build .", latest, "Ran go vet .", "Running go test ."} {
			r, ok := tt.Find(label)
			if !ok || r.Y <= prevY {
				t.Errorf("full timeline: missing or misplaced %q; texts=%v", label, tt.Texts())
				return
			}
			prevY = r.Y
		}
	}
	checkFull()
	saveSnapshot(t, tt, "timeline-standard")
	click(t, tt, "Ran go vet .") // Inspecting a step must not open the minimal timeline by default.
	toggle()
	if !a.prefs.Developer.MinimalStream {
		t.Fatal("click did not enable the minimal timeline")
	}
	if tt.HasText(earlier) || !tt.HasText(latest) || hasAccessContaining(tt, "Ran go build .") || hasAccessContaining(tt, "Ran go vet .") {
		t.Fatalf("minimal timeline must fold past notes and completed steps, not the latest note; texts=%v", tt.Texts())
	}
	live := "Running go test . · 3 steps"
	if _, ok := tt.Find("· 3 steps"); !ok {
		t.Fatalf("minimal timeline must show the current action and visible total; texts=%v", tt.Texts())
	}
	saveSnapshot(t, tt, "timeline-minimal")
	click(t, tt, live)
	if !hasAccessContaining(tt, "Ran go build .") || !hasAccessContaining(tt, "Ran go vet .") {
		t.Fatal("expanding the live row did not restore the completed steps")
	}
	click(t, tt, live)
	updates, ok := findAccessContaining(tt, "· 1 update")
	if !ok {
		t.Fatal("missing disclosure for the earlier progress note")
	}
	click(t, tt, updates.Name)
	if !tt.HasText(earlier) {
		t.Fatal("expanding the updates did not restore the earlier note")
	}
	toggle()
	checkFull()
	if !tt.HasText("Static checks passed.") {
		t.Fatal("switching back lost the expanded tool’s output")
	}
}

func TestUnphasedTimelineKeepsFinalReplies(t *testing.T) {
	const turn = "checks"
	note := &chat.AgentRenderItem{Kind: "assistant", TurnID: turn, Text: "Checking the package.", Completed: true}
	cmd := &chat.AgentRenderItem{Kind: "command", TurnID: turn, Command: "go vet .", Completed: true}
	answer := &chat.AgentRenderItem{Kind: "assistant", TurnID: turn, Text: "All checks passed.", Completed: true}
	// Even without a final-answer marker, the terminal reply owns its footer.
	// A later tool result does not turn it into a hidden progress update.
	segs := chat.GroupAgentTurnSegments([]*chat.AgentRenderItem{note, cmd, answer, cmd}, "")
	if len(segs) != 2 || segs[0].AnswerItem != answer || len(segs[0].TraceItems) != 2 || segs[0].TraceItems[0] != note || !segs[1].IsPostAnswerTail {
		t.Fatalf("lost the final reply or its preceding work: %+v", segs)
	}
	// An explicit milestone answer stays a reply even while more tools run.
	answer.Phase = "final_answer"
	segs = chat.GroupAgentTurnSegments([]*chat.AgentRenderItem{answer, cmd}, turn)
	if len(segs) != 2 || segs[0].AnswerItem != answer || !segs[1].IsActive {
		t.Fatalf("folded an explicit answer into continued work: %+v", segs)
	}
}

func TestLiveLatestThinkingAutoDisplayAndRollover(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Developer.MinimalStream = true
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("LiveThinking", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Live Thinking Check", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "running", "t-live"
	const thought1Text = "先检查 running_trace_ui.go 与 turn_trace_ui.go 的分组渲染逻辑。"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-live", Kind: "user", Completed: true, Status: "completed", Text: "排查最小流式模式下思考过程不显示的问题"},
		{ID: "th-1", TurnID: "t-live", Kind: "thought", Completed: false, Status: "running", ThoughtSummary: thought1Text, StartedAtMs: tt.Now().UnixMilli() - 2000},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	th1Init, okTh1Init := tt.Find(thought1Text)
	if !okTh1Init {
		t.Fatalf("minimal mode must auto-display initial live thinking body; texts=%v", tt.Texts())
	}
	statusInitLabel := a.msg().AgentThinkingFor("2s")
	statusInit, okStatusInit := tt.Find(statusInitLabel)
	if !okStatusInit {
		t.Fatalf("missing bottom status row %q; texts=%v", statusInitLabel, tt.Texts())
	}
	if th1Init.Y >= statusInit.Y {
		t.Fatalf("initial live thought must appear above bottom status row: thoughtY=%.1f statusY=%.1f", th1Init.Y, statusInit.Y)
	}
	thoughtHeaderBtns := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && (strings.HasPrefix(info.Name, "思考") || strings.HasPrefix(info.Name, "已思考") || strings.HasPrefix(info.Name, "Thinking") || strings.HasPrefix(info.Name, "Thought")) {
			thoughtHeaderBtns++
		}
	}
	if thoughtHeaderBtns != 1 {
		t.Fatalf("expected single bottom thinking status row with zero duplicate header, got %d buttons; texts=%v", thoughtHeaderBtns, tt.Texts())
	}
	saveSnapshot(t, tt, "live-think-minimal-1-initial")

	// After thought #1 completes and multiple tools (including an exit code 1 command) run or settle mid-turn,
	// thought #1 remains visible directly above the bottom status row + exit code badge.
	exitOne := int32(1)
	sv.Items[1].Completed = true
	sv.Items[1].Status = "completed"
	sv.Items[1].DurationMs = 2_000
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{
			ID: "cmd-1", TurnID: "t-live", Kind: "command", Completed: true, Status: "completed", DurationMs: 400,
			Command: "cat internal/ui/chat/turn_trace_ui.go",
			Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: "internal/ui/chat/turn_trace_ui.go"}},
		},
		&chat.AgentRenderItem{
			ID: "cmd-2", TurnID: "t-live", Kind: "command", Completed: true, Status: "failed", DurationMs: 850,
			Command: "go test ./internal/ui/chat -run NonExistent", ExitCode: &exitOne,
		},
	)
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	th1AfterTools, okTh1After := tt.Find(thought1Text)
	if !okTh1After {
		t.Fatalf("thought #1 must stay visible above minimal tool summary while turn is still running; texts=%v", tt.Texts())
	}
	failBadge := a.msg().AgentToolExitCode("1")
	failRect, okFail := tt.Find(failBadge)
	if !okFail {
		t.Fatalf("expected failure badge %q on bottom status row alongside live thought; texts=%v", failBadge, tt.Texts())
	}
	if th1AfterTools.Y >= failRect.Y {
		t.Fatalf("live thought #1 must sit above bottom tool status row: thoughtY=%.1f statusY=%.1f", th1AfterTools.Y, failRect.Y)
	}
	saveSnapshot(t, tt, "live-think-minimal-2-after-tools-fail")

	// When a long thought #2 arrives, thought #1 folds automatically and thought #2 auto-scrolls inside compact 180pt viewport.
	var th2Lines []string
	for i := 1; i <= 22; i++ {
		th2Lines = append(th2Lines, fmt.Sprintf("- 思考第 %02d 行：核对折叠开关、滚动锚点与状态迁移边界。", i))
	}
	th2Full := strings.Join(th2Lines, "\n")
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "th-2", TurnID: "t-live", Kind: "thought", Completed: false, Status: "running",
		ThoughtText: th2Full, StartedAtMs: tt.Now().UnixMilli(),
	})
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	if tt.HasText(thought1Text) {
		t.Fatalf("thought #1 must fold once thought #2 arrives; texts=%v", tt.Texts())
	}
	if !tt.HasText("思考第 22 行：核对折叠开关、滚动锚点与状态迁移边界。") {
		t.Fatalf("thought #2 body should be visible; texts=%v", tt.Texts())
	}
	stepsSuffix := a.msg().AgentTraceSteps(2)
	status2Btn, okStatus2Btn := findAccessContaining(tt, stepsSuffix)
	if !okStatus2Btn || !tt.HasText(failBadge) || !tt.HasText(a.msg().AgentThinkingBare()) {
		t.Fatalf("expected bottom thinking status row to preserve %q and %q; texts=%v", failBadge, stepsSuffix, tt.Texts())
	}
	line22Rect, okLine22 := tt.Find("思考第 22 行：核对折叠开关、滚动锚点与状态迁移边界。")
	if !okLine22 {
		t.Fatalf("missing line 22 in live thinking body; texts=%v", tt.Texts())
	}
	gs2 := sv.TimelineGroupState("t-live:think:th-2")
	if gs2.Scroll == nil || gs2.Scroll.MaxY <= 0 {
		t.Fatalf("expected long thought #2 body to be scrollable inside 180pt cap, scroll=%+v", gs2.Scroll)
	}
	if !gs2.PinnedBottom || gs2.Scroll.Y < gs2.Scroll.MaxY-1 {
		t.Fatalf("expected long live thought #2 to auto-follow bottom, pinned=%v y=%.1f maxY=%.1f", gs2.PinnedBottom, gs2.Scroll.Y, gs2.Scroll.MaxY)
	}
	if line22Rect.Y+line22Rect.H > status2Btn.Bounds.Y+1 {
		t.Fatalf("expected compact live thought #2 viewport above bottom status row: line22Bottom=%.1f statusY=%.1f", line22Rect.Y+line22Rect.H, status2Btn.Bounds.Y)
	}
	if uRect, okU := tt.Find("排查最小流式模式下思考过程不显示的问题"); okU {
		gapH := status2Btn.Bounds.Y - (uRect.Y + uRect.H)
		if gapH < 180 || gapH > 270 {
			t.Fatalf("expected compact <=180pt preview height between user prompt and bottom status row, got gap=%.1f", gapH)
		}
	}
	saveSnapshot(t, tt, "live-think-minimal-3-rollover-scroll")

	// Wheel scrolling away from bottom unpins without fighting subsequent streaming deltas; wheel back re-pins.
	cx := line22Rect.X + 80
	cy := line22Rect.Y - 12
	tt.Move(cx, cy)
	tt.Wheel(cx, cy, 0, -160)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if gs2.PinnedBottom || gs2.Scroll.Y >= gs2.Scroll.MaxY-2 {
		t.Fatalf("expected upward wheel inside live thought to unpin from bottom: pinned=%v y=%.1f maxY=%.1f", gs2.PinnedBottom, gs2.Scroll.Y, gs2.Scroll.MaxY)
	}
	savedScrollY := gs2.Scroll.Y
	sv.Items[len(sv.Items)-1].ThoughtText += "\n- 思考第 23 行：补充验证。"
	sv.ContentSeq++
	tt.Frame()
	if gs2.PinnedBottom || gs2.Scroll.Y > savedScrollY+1 {
		t.Fatalf("new thought delta snapped unpinned scroll back to bottom: saved=%.1f now=%.1f pinned=%v", savedScrollY, gs2.Scroll.Y, gs2.PinnedBottom)
	}
	tt.Wheel(cx, cy, 0, 500)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !gs2.PinnedBottom || gs2.Scroll.Y < gs2.Scroll.MaxY-1 {
		t.Fatalf("wheeling back to bottom should re-pin live thought: pinned=%v y=%.1f maxY=%.1f", gs2.PinnedBottom, gs2.Scroll.Y, gs2.Scroll.MaxY)
	}

	// Expanding the bottom status row reveals history downward without moving the status row upward,
	// and keeps historical thoughts collapsed unless clicked individually.
	beforeExpandY := status2Btn.Bounds.Y
	click(t, tt, status2Btn.Name)
	tt.Frame()
	tt.Frame()
	afterStatus2Btn, okAfterStatus2 := findAccessContaining(tt, stepsSuffix)
	if !okAfterStatus2 {
		t.Fatalf("missing bottom status row after expanding; texts=%v", tt.Texts())
	}
	if afterStatus2Btn.Bounds.Y < beforeExpandY-0.5 {
		t.Fatalf("bottom status row jumped upward from %.1f to %.1f on expand", beforeExpandY, afterStatus2Btn.Bounds.Y)
	}
	if !hasAccessContaining(tt, "go test ./internal/ui/chat -run NonExistent") {
		t.Fatalf("expanding bottom status row did not reveal tool steps; texts=%v", tt.Texts())
	}
	if tt.HasText(thought1Text) {
		t.Fatalf("historical thought #1 inside expanded history should stay collapsed by default; texts=%v", tt.Texts())
	}
	click(t, tt, afterStatus2Btn.Name)
	tt.Frame()

	// Commentary supersedes thought #2; a later thought #3 renders below commentary and above the bottom status row.
	sv.Items[len(sv.Items)-1].Completed = true
	sv.Items[len(sv.Items)-1].Status = "completed"
	sv.Items[len(sv.Items)-1].DurationMs = 3_000
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "comm-1", TurnID: "t-live", Kind: "commentary", Phase: "commentary", Completed: true, Status: "completed",
		Text: "已完成核心路径排查，正在准备修改补丁。",
	})
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	if tt.HasText("思考第 22 行：核对折叠开关、滚动锚点与状态迁移边界。") {
		t.Fatalf("commentary note must supersede and fold thought #2; texts=%v", tt.Texts())
	}
	if !tt.HasText("已完成核心路径排查，正在准备修改补丁。") {
		t.Fatalf("missing commentary text; texts=%v", tt.Texts())
	}

	const thought3Text = "在最终回复前确认测试与安装流程。"
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "th-3", TurnID: "t-live", Kind: "thought", Completed: false, Status: "running",
		ThoughtSummary: thought3Text, StartedAtMs: tt.Now().UnixMilli(),
	})
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	th3Bounds, okTh3 := tt.Find(thought3Text)
	if !okTh3 {
		t.Fatalf("thought #3 after commentary should auto-open; texts=%v", tt.Texts())
	}
	commBounds, _ := tt.Find("已完成核心路径排查，正在准备修改补丁。")
	status3Btn, okStatus3 := findAccessContaining(tt, stepsSuffix)
	if !okStatus3 || th3Bounds.Y <= commBounds.Y || th3Bounds.Y >= status3Btn.Bounds.Y {
		t.Fatalf("thought #3 should sit below commentary (%.1f) and above bottom status row (%.1f), got %.1f", commBounds.Y, status3Btn.Bounds.Y, th3Bounds.Y)
	}

	// Settling with final_answer collapses thoughts into Worked for summary.
	sv.Items[len(sv.Items)-1].Completed = true
	sv.Items[len(sv.Items)-1].Status = "completed"
	sv.Items[len(sv.Items)-1].DurationMs = 1_500
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "ans-1", TurnID: "t-live", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
		Text: "已修复运行态最新思考展示。",
	})
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	if tt.HasText(thought1Text) || tt.HasText(thought3Text) || tt.HasText("思考第 22 行：核对折叠开关、滚动锚点与状态迁移边界。") {
		t.Fatalf("settled turn must collapse auto-opened thoughts; texts=%v", tt.Texts())
	}
	if !tt.HasText("已修复运行态最新思考展示。") {
		t.Fatalf("missing settled final answer; texts=%v", tt.Texts())
	}

	// Standard timeline (MinimalStream=false, en) also opens only the latest unsuperseded thought
	// in an 180pt compact preview while running, and expands up to 320pt when manually clicked.
	a.setLanguage("en")
	a.prefs.Developer.MinimalStream = false
	var stdTh1Lines []string
	for i := 1; i <= 26; i++ {
		stdTh1Lines = append(stdTh1Lines, fmt.Sprintf("- Standard phase one line %02d for compact preview verification.", i))
	}
	sv.Status, sv.ActiveTurnID = "running", "t-std"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "su-1", TurnID: "t-std", Kind: "user", Completed: true, Status: "completed", Text: "Verify standard mode"},
		{ID: "sth-1", TurnID: "t-std", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2_000, ThoughtText: strings.Join(stdTh1Lines, "\n")},
		{ID: "scmd-1", TurnID: "t-std", Kind: "command", Completed: false, Status: "running", Command: "go vet ."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Standard phase one line 01 for compact preview verification.") {
		t.Fatalf("standard mode must keep latest unsuperseded thought open while tools run; texts=%v", tt.Texts())
	}
	gsStd1 := sv.TimelineGroupState("t-std:think:sth-1")
	if gsStd1.Scroll == nil || gsStd1.Scroll.MaxY <= 0 {
		t.Fatalf("expected standard auto-opened thought scroll state, scroll=%+v", gsStd1.Scroll)
	}
	compactMaxY := gsStd1.Scroll.MaxY
	click(t, tt, "Thought for 2s")
	tt.Frame()
	if tt.HasText("Standard phase one line 01 for compact preview verification.") {
		t.Fatalf("manual click on auto-opened standard thought should collapse it; texts=%v", tt.Texts())
	}
	click(t, tt, "Thought for 2s")
	tt.Frame()
	tt.Frame()
	fullMaxY := gsStd1.Scroll.MaxY
	if compactMaxY-fullMaxY < 120 {
		t.Fatalf("expected manually expanded standard thought to expand from 180pt to 320pt: compactMaxY=%.1f fullMaxY=%.1f", compactMaxY, fullMaxY)
	}
	click(t, tt, "Thought for 2s")
	tt.Frame()

	sv.Items[2].Completed = true
	sv.Items[2].Status = "completed"
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "sth-2", TurnID: "t-std", Kind: "thought", Completed: false, Status: "running", ThoughtSummary: "Standard phase two reasoning.",
	})
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	if tt.HasText("Standard phase one line 01 for compact preview verification.") || !tt.HasText("Standard phase two reasoning.") {
		t.Fatalf("standard mode must fold thought #1 and open thought #2; texts=%v", tt.Texts())
	}
	sv.Items[3].Completed = true
	sv.Items[3].Status = "completed"
	sv.Items[3].DurationMs = 1_000
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "sans-1", TurnID: "t-std", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Standard turn finished.",
	})
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	if tt.HasText("Standard phase one line 01 for compact preview verification.") || tt.HasText("Standard phase two reasoning.") {
		t.Fatalf("settled standard turn must collapse auto-opened thoughts; texts=%v", tt.Texts())
	}
	if tt.FramePending() {
		t.Fatal("expected zero pending frames at rest")
	}
}

func TestMultiCompactionTurnTimelineLayoutAndSnapshots(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.material = 1
	a.prefs.Developer.MinimalStream = true
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("keelkit", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := h.svc.CreateSession(proj.ID, "Keel 扩展管理读取失败与去重修复", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	_, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: sess.ID, ParentThreadID: "th-parent", ThreadID: "th-compile",
		Title: "Engine Compile", Status: agentproto.SubagentStatusCompleted,
		StartedAtMs: now - 2_000_000, CompletedAtMs: now - 1_900_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, snap, _, err = h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: sess.ID, ParentThreadID: "th-parent", ThreadID: "th-f1",
		Title: "Sync Probe 1", Status: agentproto.SubagentStatusFailed,
		StartedAtMs: now - 900_000, CompletedAtMs: now - 850_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, snap, _, err = h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: sess.ID, ParentThreadID: "th-parent", ThreadID: "th-f2",
		Title: "Sync Probe 2", Status: agentproto.SubagentStatusFailed,
		StartedAtMs: now - 900_000, CompletedAtMs: now - 840_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1360, 860)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "running", "turn-long"
	sv.OlderPull.TurnOmitted = map[string]*chat.AgentTurnOmittedState{
		"turn-long": {Count: 386},
	}

	mkCompact := func(id string, fromTok, toTok, durMs int64) *chat.AgentRenderItem {
		return &chat.AgentRenderItem{
			ID: id, TurnID: "turn-long", Kind: "compaction", Completed: true, Status: "completed", DurationMs: durMs,
			DetailMeta: chat.AgentRenderDetailMeta{CompactedFromTokens: fromTok, CompactedToTokens: toTok},
		}
	}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-long", TurnID: "turn-long", Kind: "user", Completed: true, Status: "completed", SentAtMs: now - 3_600_000,
			Text: "Why are the synced records from an old device? Auto-sync does not match expectations — I want deletion and extension updates to sync automatically across devices."},
		{ID: "c1", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 26_000, Command: "swift test --filter ExtensionStore"},
		mkCompact("cmp-1", 239_000, 30_100, 51_000),
		{ID: "c2", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 137_000, Command: "swift test --filter ProfileSync"},
		mkCompact("cmp-2", 240_000, 30_100, 14_000),
		{ID: "c3", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 2_299_000, Command: "xcodebuild -scheme KeelKit"},
		{ID: "sub-compile", TurnID: "turn-long", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusCompleted,
			Subagents: []agentproto.SubagentStateMeta{{SubagentID: "codex:th-compile", ThreadID: "th-compile", Title: "Engine Compile", Status: agentproto.SubagentStatusCompleted}}},
		mkCompact("cmp-3", 237_000, 30_000, 45_000),
		{ID: "c4", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 580_000, Command: "swift test --filter PolicyMerge"},
		{ID: "sub-f1", TurnID: "turn-long", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusFailed,
			Subagents: []agentproto.SubagentStateMeta{{SubagentID: "codex:th-f1", ThreadID: "th-f1", Title: "Sync Probe 1", Status: agentproto.SubagentStatusFailed}}},
		{ID: "sub-f2", TurnID: "turn-long", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusFailed,
			Subagents: []agentproto.SubagentStateMeta{{SubagentID: "codex:th-f2", ThreadID: "th-f2", Title: "Sync Probe 2", Status: agentproto.SubagentStatusFailed}}},
		mkCompact("cmp-4", 240_000, 29_000, 23_000),
		{ID: "c5", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "grep -rn SyncIncoming Sources"},
		{ID: "c6", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "grep -rn adoptStableDeviceID Sources"},
		{ID: "c7", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "grep -rn ExtensionPolicy Tests"},
		{ID: "c8", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "grep -rn pending Sources"},
		{ID: "c9", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "grep -rn CloudKitEnvelope Sources"},
		{ID: "c10", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "grep -rn applyState Sources"},
		{ID: "c11", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "grep -rn removeExtension Sources"},
		{ID: "c12", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "grep -rn updateExtension Sources"},
		{ID: "c13", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 1_000, Command: "swift test --filter Convergence"},
		{ID: "th-live", TurnID: "turn-long", Kind: "thought", Completed: false, Status: "running",
			ThoughtText: "Let me finish reading adoptStableDeviceID, SyncIncoming, and the ExtensionPolicy tests to verify conflict resolution."},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	loadLabel := a.msg().AgentTurnLoadEarlierSteps(386)
	loadBtn, okLoad := tt.AccessByRole(ui.RoleButton, loadLabel)
	if !okLoad {
		t.Fatalf("expected omitted steps pill button %q, access=%+v", loadLabel, tt.AccessAll())
	}
	subSingleBtn, okSingle := tt.AccessByRole(ui.RoleButton, "Engine Compile · Completed")
	subGroupBtn, okGroup := tt.AccessByRole(ui.RoleButton, "2 subagents · 2 failed")
	if !okSingle || !okGroup {
		t.Fatalf("expected single and group subagent buttons, single=%v group=%v access=%+v", okSingle, okGroup, tt.AccessAll())
	}
	phase1Btn, okPhase1 := tt.AccessByRole(ui.RoleButton, "Ran 3 commands · 3 steps · 2 compactions")
	phase2Btn, okPhase2 := tt.AccessByRole(ui.RoleButton, "Ran 1 command · 1 compaction")
	phase3Btn, okPhase3 := findAccessContaining(tt, "· 9 steps")
	if !okPhase1 || !okPhase2 || !okPhase3 {
		t.Fatalf("expected one work row per phase around subagent groups, phase1=%v phase2=%v phase3=%v texts=%v", okPhase1, okPhase2, okPhase3, tt.Texts())
	}
	if math.Abs(float64(loadBtn.Bounds.X-(phase1Btn.Bounds.X+6))) > 8 {
		t.Fatalf("expected Load earlier steps pill left-aligned near trace column (loadX=%.1f workX=%.1f)", loadBtn.Bounds.X, phase1Btn.Bounds.X)
	}
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "Compacted context") {
			t.Fatalf("did not expect top-level Compacted context divider during collapsed running turn, texts=%v", tt.Texts())
		}
	}
	// Subagent groups must stay at their chronological position: work phase,
	// Engine Compile, next work phase, parallel probes, final work phase.
	if !(phase1Btn.Bounds.Y < subSingleBtn.Bounds.Y &&
		subSingleBtn.Bounds.Y < phase2Btn.Bounds.Y &&
		phase2Btn.Bounds.Y < subGroupBtn.Bounds.Y &&
		subGroupBtn.Bounds.Y < phase3Btn.Bounds.Y) {
		t.Fatalf("expected subagents interleaved between work phases, phase1=%.1f single=%.1f phase2=%.1f group=%.1f phase3=%.1f",
			phase1Btn.Bounds.Y, subSingleBtn.Bounds.Y, phase2Btn.Bounds.Y, subGroupBtn.Bounds.Y, phase3Btn.Bounds.Y)
	}
	saveSnapshot(t, tt, "timeline-multi-compaction-running-light")

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot(t, tt, "timeline-multi-compaction-running-dark")

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()

	// Expand the first running work phase -> its compaction rows appear inside
	// the chronological rail, before the subagent that followed them.
	ephBtn, okEph := tt.AccessByRole(ui.RoleButton, "Ran 3 commands · 3 steps · 2 compactions")
	if !okEph {
		t.Fatalf("expected first running work phase button, access=%+v", tt.AccessAll())
	}
	tt.ClickAt(ephBtn.Bounds.X+16, ephBtn.Bounds.Y+ephBtn.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Compacted context · 239K → 30.1K · 51s") || !tt.HasText("Compacted context · 240K → 30.1K · 14s") {
		t.Fatalf("expected inline compaction rows inside expanded running rail, texts=%v", tt.Texts())
	}
	subAfterExpand, okSubAfterExpand := tt.AccessByRole(ui.RoleButton, "Engine Compile · Completed")
	cmp12, okCmp12 := findAccessContaining(tt, "Compacted context · 240K → 30.1K · 14s")
	if !okSubAfterExpand || !okCmp12 || cmp12.Bounds.Y+1 > subAfterExpand.Bounds.Y {
		t.Fatalf("expected first phase compactions before Engine Compile, cmp=%v sub=%v", okCmp12, okSubAfterExpand)
	}
	saveSnapshot(t, tt, "timeline-multi-compaction-running-expanded")

	// Collapse back before settling.
	ephBtn, okEph = tt.AccessByRole(ui.RoleButton, "Ran 3 commands · 3 steps · 2 compactions")
	if okEph {
		tt.ClickAt(ephBtn.Bounds.X+16, ephBtn.Bounds.Y+ephBtn.Bounds.H/2)
		tt.Frame()
	}

	// Settle the turn with a final answer -> single Worked for row with · 4 compactions.
	sv.Items[len(sv.Items)-1].Completed = true
	sv.Items[len(sv.Items)-1].Status = "completed"
	sv.Items[len(sv.Items)-1].DurationMs = 12_000
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "ans-long", TurnID: "turn-long", Kind: "assistant", Phase: "final_answer",
		Completed: true, Status: "completed", Text: "Fixed SyncIncoming version convergence and device deduplication.",
	})
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	workedCount := 0
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "Worked for ") {
			workedCount++
		}
		if strings.HasPrefix(txt, "Compacted context") {
			t.Fatalf("did not expect top-level Compacted context divider in settled collapsed turn, texts=%v", tt.Texts())
		}
	}
	if workedCount != 1 || !tt.HasText("· 4 compactions") {
		t.Fatalf("expected 1 unified Worked for row with · 4 compactions, workedCount=%d texts=%v", workedCount, tt.Texts())
	}
	saveSnapshot(t, tt, "timeline-multi-compaction-settled-light")

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot(t, tt, "timeline-multi-compaction-settled-dark")

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()

	// Expand Worked for -> reveals inline compactions inside rail.
	workedBtn, okWorked := findAccessContaining(tt, "· 4 compactions")
	if !okWorked {
		t.Fatalf("expected settled Worked for button with compaction suffix, access=%+v", tt.AccessAll())
	}
	tt.ClickAt(workedBtn.Bounds.X+16, workedBtn.Bounds.Y+workedBtn.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Compacted context · 239K → 30.1K · 51s") {
		t.Fatalf("expected inline compaction row inside expanded Worked for rail, texts=%v", tt.Texts())
	}
	settledSub, okSettledSub := tt.AccessByRole(ui.RoleButton, "Engine Compile · Completed")
	settledGroup, okSettledGroup := tt.AccessByRole(ui.RoleButton, "2 subagents · 2 failed")
	beforeSub, okBeforeSub := findAccessContaining(tt, "Compacted context · 240K → 30.1K · 14s")
	afterSub, okAfterSub := findAccessContaining(tt, "Compacted context · 237K → 30K · 45s")
	afterGroup, okAfterGroup := findAccessContaining(tt, "Compacted context · 240K → 29K · 23s")
	if !okSettledSub || !okSettledGroup || !okBeforeSub || !okAfterSub || !okAfterGroup {
		t.Fatalf("expected settled subagent groups between compaction rows, sub=%v group=%v before=%v afterSub=%v afterGroup=%v",
			okSettledSub, okSettledGroup, okBeforeSub, okAfterSub, okAfterGroup)
	}
	if !(beforeSub.Bounds.Y < settledSub.Bounds.Y && settledSub.Bounds.Y < afterSub.Bounds.Y &&
		afterSub.Bounds.Y < settledGroup.Bounds.Y && settledGroup.Bounds.Y < afterGroup.Bounds.Y) {
		t.Fatalf("expected settled subagents interleaved chronologically, before=%.1f single=%.1f afterSub=%.1f group=%.1f afterGroup=%.1f",
			beforeSub.Bounds.Y, settledSub.Bounds.Y, afterSub.Bounds.Y, settledGroup.Bounds.Y, afterGroup.Bounds.Y)
	}

	// Standalone manual /compact turn still shows centered divider.
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "u-compact", TurnID: "turn-compact", Kind: "user", Completed: true, Status: "completed", Text: "/compact"},
		&chat.AgentRenderItem{
			ID: "cmp-manual", TurnID: "turn-compact", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 19_000,
			DetailMeta: chat.AgentRenderDetailMeta{CompactedFromTokens: 180_000, CompactedToTokens: 28_000},
		},
	)
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Compacted context · 180K → 28K · 19s") {
		t.Fatalf("expected standalone manual /compact divider to remain visible, texts=%v", tt.Texts())
	}
}
