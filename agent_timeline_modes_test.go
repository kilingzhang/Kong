package main

import (
	"fmt"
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

func TestExpandDetailedStepsSwitchChangesCurrentTimeline(t *testing.T) {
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
		sw, ok := settings.AccessByRole(ui.RoleSwitch, a.msg().ExperimentalExpandDetailedStepsTitle())
		if !ok {
			t.Fatal("missing expand detailed steps switch in session settings")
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

	// Default is now focused A3 mode.
	if a.prefs.Developer.ExpandDetailedSteps {
		t.Fatal("expected ExpandDetailedSteps off by default")
	}
	if tt.HasText(earlier) || !tt.HasText(latest) || hasAccessContaining(tt, "Ran go build .") || hasAccessContaining(tt, "Ran go vet .") {
		t.Fatalf("focused timeline must fold past notes and completed steps, not the latest note; texts=%v", tt.Texts())
	}
	live := "Running go test . · 3 steps"
	if _, ok := tt.Find("3 steps"); !ok {
		t.Fatalf("focused timeline must show the current action and total step chip; texts=%v", tt.Texts())
	}
	saveSnapshot(t, tt, "timeline-a3-focused")
	click(t, tt, live)
	if !hasAccessContaining(tt, "Ran go build .") || !hasAccessContaining(tt, "Ran go vet .") {
		t.Fatal("expanding the live row did not restore the completed steps")
	}
	buildR, _ := tt.Find("Ran go build .")
	liveBtn, _ := tt.AccessByRole(ui.RoleButton, live)
	if buildR.Y <= liveBtn.Bounds.Y {
		t.Fatalf("expanded history in A3 must open below main focus row: buildY=%.1f liveY=%.1f", buildR.Y, liveBtn.Bounds.Y)
	}
	click(t, tt, live)
	updates, ok := findAccessContaining(tt, a.msg().AgentUpdatesCount(1))
	if !ok {
		t.Fatal("missing disclosure for the earlier progress note")
	}
	click(t, tt, updates.Name)
	if !tt.HasText(earlier) {
		t.Fatal("expanding the updates did not restore the earlier note")
	}

	// Turn ON "Always expand detailed steps" -> immediate chronological view.
	toggle()
	if !a.prefs.Developer.ExpandDetailedSteps {
		t.Fatal("click did not enable Always expand detailed steps")
	}
	checkFull()
	saveSnapshot(t, tt, "timeline-expanded-steps")
	click(t, tt, "Ran go vet .")
	toggle()
	if hasAccessContaining(tt, "Ran go build .") {
		t.Fatal("switching back off did not restore focused timeline")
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
	const thought1Text = "先检查 `running_trace_ui.go` 与 `turn_trace_ui.go` 的分组渲染逻辑。"
	const thought1Rendered = "先检查 running_trace_ui.go 与 turn_trace_ui.go 的分组渲染逻辑。"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-live", Kind: "user", Completed: true, Status: "completed", Text: "排查默认聚焦模式下思考过程与工具步骤顺序"},
		{ID: "th-1", TurnID: "t-live", Kind: "thought", Completed: false, Status: "running", ThoughtSummary: thought1Text, StartedAtMs: tt.Now().UnixMilli() - 2000},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	th1Init, okTh1Init := tt.Find(thought1Rendered)
	if !okTh1Init {
		t.Fatalf("focused mode must auto-display initial live thinking body; texts=%v", tt.Texts())
	}
	statusInitLabel := a.msg().AgentThinkingNow()
	statusInit, okStatusInit := tt.Find(statusInitLabel)
	if !okStatusInit {
		t.Fatalf("missing main focus row %q; texts=%v", statusInitLabel, tt.Texts())
	}
	if !tt.HasText("2s") {
		t.Fatalf("expected 2s tabular timer on main focus row; texts=%v", tt.Texts())
	}
	if statusInit.Y >= th1Init.Y {
		t.Fatalf("main focus row must sit ABOVE live thinking preview in A3: statusY=%.1f thoughtY=%.1f", statusInit.Y, th1Init.Y)
	}
	thoughtHeaderBtns := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && (strings.HasPrefix(info.Name, statusInitLabel) || strings.HasPrefix(info.Name, "Thinking")) {
			thoughtHeaderBtns++
		}
	}
	if thoughtHeaderBtns != 1 {
		t.Fatalf("expected single main focus button, got %d; access=%+v", thoughtHeaderBtns, tt.AccessAll())
	}
	saveSnapshot(t, tt, "live-think-a3-1-initial")

	// After thought #1 settles and a tool runs, the latest unsuperseded thought stays visible
	// below the main focus row both while tools execute and during inter-tool LLM waits,
	// while failed exit-code badges stay hidden inside history.
	exitOne := int32(1)
	sv.Items[1].Completed = true
	sv.Items[1].Status = "completed"
	sv.Items[1].DurationMs = 2_000
	cmd1 := &chat.AgentRenderItem{
		ID: "cmd-1", TurnID: "t-live", Kind: "command", Completed: false, Status: "running",
		Command: "cat internal/ui/chat/turn_trace_ui.go",
		Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: "internal/ui/chat/turn_trace_ui.go"}},
	}
	sv.Items = append(sv.Items, cmd1)
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	toolRunLabel := chat.AgentToolStepLabel(a.msg(), h.repoDir, cmd1)
	toolRunBtn, okToolRun := findAccessContaining(tt, toolRunLabel)
	th1WhileTool, okTh1WhileTool := tt.Find(thought1Rendered)
	if !okToolRun || !okTh1WhileTool || toolRunBtn.Bounds.Y >= th1WhileTool.Y {
		t.Fatalf("expected latest thought #1 to stay visible below active tool row %q: okTool=%v okThought=%v toolY=%.1f thoughtY=%.1f texts=%v",
			toolRunLabel, okToolRun, okTh1WhileTool, toolRunBtn.Bounds.Y, th1WhileTool.Y, tt.Texts())
	}

	cmd1.Completed = true
	cmd1.Status = "completed"
	cmd1.DurationMs = 400
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "cmd-2", TurnID: "t-live", Kind: "command", Completed: true, Status: "failed", DurationMs: 850,
		Command: "go test ./internal/ui/chat -run NonExistent", ExitCode: &exitOne,
	})
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	th1AfterTools, okTh1AfterTools := tt.Find(thought1Rendered)
	if !okTh1AfterTools {
		t.Fatalf("latest unsuperseded thought #1 must remain visible during inter-tool wait; texts=%v", tt.Texts())
	}
	failBadge := a.msg().AgentToolExitCode("1")
	if tt.HasText(failBadge) {
		t.Fatalf("collapsed main focus row must not pin noisy %q badge; texts=%v", failBadge, tt.Texts())
	}
	stepsChip := a.msg().AgentTraceExecutedSteps(2)
	waitBtn, okWaitBtn := findAccessContaining(tt, stepsChip)
	if !okWaitBtn || !tt.HasText(a.msg().AgentWorkingLive()) {
		t.Fatalf("expected main focus row with %q and %q; texts=%v", a.msg().AgentWorkingLive(), stepsChip, tt.Texts())
	}
	if waitBtn.Bounds.Y >= th1AfterTools.Y {
		t.Fatalf("main focus row must sit ABOVE thought #1 during inter-tool wait: focusY=%.1f thoughtY=%.1f", waitBtn.Bounds.Y, th1AfterTools.Y)
	}
	saveSnapshot(t, tt, "live-think-a3-2-after-tools-fail")

	// When a long thought #2 arrives, main focus row says "正在思考 · 已执行 2 步" above a ~6-line scroll preview.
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

	if !tt.HasText("思考第 22 行：核对折叠开关、滚动锚点与状态迁移边界。") {
		t.Fatalf("thought #2 body should be visible; texts=%v", tt.Texts())
	}
	status2Btn, okStatus2Btn := findAccessContaining(tt, stepsChip)
	if !okStatus2Btn || !tt.HasText(statusInitLabel) {
		t.Fatalf("expected main focus button with %q and %q; texts=%v", statusInitLabel, stepsChip, tt.Texts())
	}
	line22Rect, okLine22 := tt.Find("思考第 22 行：核对折叠开关、滚动锚点与状态迁移边界。")
	if !okLine22 {
		t.Fatalf("missing line 22 in live thinking body; texts=%v", tt.Texts())
	}
	if line22Rect.Y < status2Btn.Bounds.Y+status2Btn.Bounds.H-1 {
		t.Fatalf("expected live thought #2 below main focus row: line22Y=%.1f statusBottom=%.1f", line22Rect.Y, status2Btn.Bounds.Y+status2Btn.Bounds.H)
	}
	bottomDelta := (line22Rect.Y + line22Rect.H) - (status2Btn.Bounds.Y + status2Btn.Bounds.H)
	if bottomDelta < 95 || bottomDelta > 135 {
		t.Fatalf("expected compact ~6-line (112pt) preview below main focus row, got bottom delta=%.1f", bottomDelta)
	}
	gs2 := sv.TimelineGroupState("t-live:think:th-2")
	if gs2.Scroll == nil || gs2.Scroll.MaxY <= 0 {
		t.Fatalf("expected long thought #2 body to be scrollable inside 112pt cap, scroll=%+v", gs2.Scroll)
	}
	if !gs2.PinnedBottom || gs2.Scroll.Y < gs2.Scroll.MaxY-1 {
		t.Fatalf("expected long live thought #2 to auto-follow bottom, pinned=%v y=%.1f maxY=%.1f", gs2.PinnedBottom, gs2.Scroll.Y, gs2.Scroll.MaxY)
	}
	saveSnapshot(t, tt, "live-think-a3-3-rollover-scroll")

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

	// Expanding the main focus row opens history (with historical cmd-2 exit code badge) BELOW the main focus row.
	// The row only travels up toward the reveal inset, never down, and historical thought #1 stays collapsed
	// unless clicked individually.
	beforeExpandY := status2Btn.Bounds.Y
	click(t, tt, status2Btn.Name)
	tt.Frame()
	tt.Frame()
	afterStatus2Btn, okAfterStatus2 := findAccessContaining(tt, stepsChip)
	if !okAfterStatus2 {
		t.Fatalf("missing main focus row after expanding; texts=%v", tt.Texts())
	}
	if afterStatus2Btn.Bounds.Y > beforeExpandY+0.5 {
		t.Fatalf("main focus row jumped downward from %.1f to %.1f on expand", beforeExpandY, afterStatus2Btn.Bounds.Y)
	}
	cmd2Access, okCmd2 := findAccessContaining(tt, "go test ./internal/ui/chat -run NonExistent")
	if !okCmd2 || !tt.HasText(failBadge) {
		t.Fatalf("expanding history did not reveal tool steps and inline exit code badge; texts=%v", tt.Texts())
	}
	if cmd2Access.Bounds.Y <= afterStatus2Btn.Bounds.Y {
		t.Fatalf("expected expanded history cmd-2 below main focus row: cmd2Y=%.1f focusY=%.1f", cmd2Access.Bounds.Y, afterStatus2Btn.Bounds.Y)
	}
	if tt.HasText(thought1Rendered) {
		t.Fatalf("historical thought #1 inside expanded history should stay collapsed by default; texts=%v", tt.Texts())
	}
	click(t, tt, afterStatus2Btn.Name)
	tt.Frame()

	// Commentary supersedes thought #2; later thought #3 renders below main focus row.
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
	status3Btn, okStatus3 := findAccessContaining(tt, stepsChip)
	if !okStatus3 || th3Bounds.Y <= status3Btn.Bounds.Y || status3Btn.Bounds.Y <= commBounds.Y {
		t.Fatalf("expected commentary (%.1f) < main focus row (%.1f) < thought #3 (%.1f)", commBounds.Y, status3Btn.Bounds.Y, th3Bounds.Y)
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
	if tt.HasText(thought1Rendered) || tt.HasText(thought3Text) || tt.HasText("思考第 22 行：核对折叠开关、滚动锚点与状态迁移边界。") {
		t.Fatalf("settled turn must collapse auto-opened thoughts; texts=%v", tt.Texts())
	}
	if !tt.HasText("已修复运行态最新思考展示。") {
		t.Fatalf("missing settled final answer; texts=%v", tt.Texts())
	}

	// Expanded Detailed Steps (ExpandDetailedSteps=true, en) opens the latest unsuperseded thought
	// in an 180pt compact preview while running, and expands up to 320pt when manually clicked.
	a.setLanguage("en")
	a.prefs.Developer.ExpandDetailedSteps = true
	var stdTh1Lines []string
	for i := 1; i <= 26; i++ {
		stdTh1Lines = append(stdTh1Lines, fmt.Sprintf("- Standard phase one line %02d for compact preview verification.", i))
	}
	sv.Status, sv.ActiveTurnID = "running", "t-std"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "su-1", TurnID: "t-std", Kind: "user", Completed: true, Status: "completed", Text: "Verify detailed steps mode"},
		{ID: "sth-1", TurnID: "t-std", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2_000, ThoughtText: strings.Join(stdTh1Lines, "\n")},
		{ID: "scmd-1", TurnID: "t-std", Kind: "command", Completed: false, Status: "running", Command: "go vet ."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Standard phase one line 01 for compact preview verification.") {
		t.Fatalf("detailed mode must keep latest unsuperseded thought open while tools run; texts=%v", tt.Texts())
	}
	gsStd1 := sv.TimelineGroupState("t-std:think:sth-1")
	if gsStd1.Scroll == nil || gsStd1.Scroll.MaxY <= 0 {
		t.Fatalf("expected detailed auto-opened thought scroll state, scroll=%+v", gsStd1.Scroll)
	}
	compactMaxY := gsStd1.Scroll.MaxY
	click(t, tt, "Thought for 2s")
	tt.Frame()
	if tt.HasText("Standard phase one line 01 for compact preview verification.") {
		t.Fatalf("manual click on auto-opened detailed thought should collapse it; texts=%v", tt.Texts())
	}
	click(t, tt, "Thought for 2s")
	tt.Frame()
	tt.Frame()
	fullMaxY := gsStd1.Scroll.MaxY
	if compactMaxY-fullMaxY < 120 {
		t.Fatalf("expected manually expanded detailed thought to expand from 180pt to 320pt: compactMaxY=%.1f fullMaxY=%.1f", compactMaxY, fullMaxY)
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
		t.Fatalf("detailed mode must fold thought #1 and open thought #2; texts=%v", tt.Texts())
	}
	sv.Items[3].Completed = true
	sv.Items[3].Status = "completed"
	sv.Items[3].DurationMs = 1_000
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "sans-1", TurnID: "t-std", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Detailed turn finished.",
	})
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	if tt.HasText("Standard phase one line 01 for compact preview verification.") || tt.HasText("Standard phase two reasoning.") {
		t.Fatalf("settled detailed turn must collapse auto-opened thoughts; texts=%v", tt.Texts())
	}
	if tt.FramePending() {
		t.Fatal("expected zero pending frames at rest")
	}
}

func TestFocusedExpandLiftsRunningCardAboveHistory(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("FocusedExpand", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Focused Expand", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 420)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "running", "t-1"
	items := []*chat.AgentRenderItem{{
		ID: "u-1", TurnID: "t-1", Kind: "user", Completed: true, Status: "completed",
		Text: "Audit the focused running trace expansion behavior",
	}}
	for i := 0; i < 40; i++ {
		items = append(items, &chat.AgentRenderItem{
			ID: fmt.Sprintf("c-%d", i), TurnID: "t-1", Kind: "command", Completed: true, Status: "completed",
			Command: fmt.Sprintf("step %d", i), DurationMs: 1000,
		})
	}
	items = append(items, &chat.AgentRenderItem{
		ID: "c-live", TurnID: "t-1", Kind: "command", Status: "running", Command: "long running step",
	})
	sv.Items = items
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	viewport := pv.MdLayout.ChatViewportBounds
	inset := max(float32(24), min(float32(120), viewport.H*0.3))
	mainBtn, okMain := findAccessContaining(tt, "41 steps")
	if !okMain {
		t.Fatalf("expected focused main row with step count, access=%+v texts=%v", tt.AccessAll(), tt.Texts())
	}
	if mainBtn.Bounds.Y <= viewport.Y+inset {
		t.Fatalf("precondition: running card should sit below the reveal inset before expanding, y=%.1f insetY=%.1f", mainBtn.Bounds.Y, viewport.Y+inset)
	}
	if !pv.Creating.PinnedBottom || pv.Scroll.Y < pv.Scroll.MaxY-2 {
		t.Fatalf("expected long running turn pinned to bottom, pinned=%v y=%.1f maxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}

	// Expanding opens the history below the running card and lifts the card to the
	// reveal inset so the start of the history stays visible.
	click(t, tt, mainBtn.Name)
	tt.Frame()
	tt.Frame()
	afterBtn, okAfter := findAccessContaining(tt, "41 steps")
	if !okAfter {
		t.Fatalf("missing focused main row after expanding, access=%+v texts=%v", tt.AccessAll(), tt.Texts())
	}
	if afterBtn.Bounds.Y > viewport.Y+inset+1 {
		t.Fatalf("expanding should lift the running card to the reveal inset, y=%.1f targetY=%.1f", afterBtn.Bounds.Y, viewport.Y+inset)
	}
	histStep, okHist := findAccessContaining(tt, "Ran step 0")
	if !okHist || histStep.Bounds.Y <= afterBtn.Bounds.Y {
		t.Fatalf("expanded history should open below the running card, histY=%.1f cardY=%.1f ok=%v", histStep.Bounds.Y, afterBtn.Bounds.Y, okHist)
	}
	saveSnapshot(t, tt, "focused-expand-lifts-running-card")
}

func TestMultiCompactionTurnTimelineLayoutAndSnapshots(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.material = 1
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
	_, snap, _, err = h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: sess.ID, ParentThreadID: "th-parent", ThreadID: "th-auth",
		Title: "Explore", Role: "Explore", Status: agentproto.SubagentStatusRunning,
		Prompt: "Audit token refresh race across multi-device sync",
		StartedAtMs: now - 38_000,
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
		{ID: "sub-compile", TurnID: "turn-long", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusCompleted, DurationMs: 100_000,
			Subagents: []agentproto.SubagentStateMeta{{SubagentID: "codex:th-compile", ThreadID: "th-compile", Title: "Engine Compile", Status: agentproto.SubagentStatusCompleted}}},
		mkCompact("cmp-3", 237_000, 30_000, 45_000),
		{ID: "c4", TurnID: "turn-long", Kind: "command", Completed: true, Status: "completed", DurationMs: 580_000, Command: "swift test --filter PolicyMerge"},
		{ID: "sub-f1", TurnID: "turn-long", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusFailed, DurationMs: 50_000,
			Subagents: []agentproto.SubagentStateMeta{{SubagentID: "codex:th-f1", ThreadID: "th-f1", Title: "Sync Probe 1", Status: agentproto.SubagentStatusFailed}}},
		{ID: "sub-f2", TurnID: "turn-long", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusFailed, DurationMs: 60_000,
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
		{ID: "sub-auth", TurnID: "turn-long", Kind: "subagent", Completed: false, Status: agentproto.SubagentStatusRunning, StartedAtMs: now - 38_000,
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "codex:th-auth", ThreadID: "th-auth", Title: "Explore", Role: "Explore",
				Message: "Audit token refresh race across multi-device sync", Status: agentproto.SubagentStatusRunning, StartedAtMs: now - 38_000,
			}}},
		{ID: "th-live", TurnID: "turn-long", Kind: "thought", Completed: false, Status: "running",
			ThoughtText: "Let me finish reading `adoptStableDeviceID`, `SyncIncoming`, and the `ExtensionPolicy` tests to verify conflict resolution and device deduplication across reconnect cycles."},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	// Default focused A3 running mode:
	// - Single main focus row ("Thinking" + "17 steps"), NO settled subagents outside, NO top-level compaction dividers.
	// - Live thought preview directly below main focus row.
	// - Only active subagent ("Audit token refresh race...") below live thought, with no unhovered Stop pill.
	mainFocusBtn, okFocus := tt.AccessByRole(ui.RoleButton, "Thinking · 17 steps")
	if !okFocus {
		t.Fatalf("expected single unified A3 main focus row 'Thinking · 17 steps', access=%+v texts=%v", tt.AccessAll(), tt.Texts())
	}
	if tt.HasText("Engine Compile") || tt.HasText("Sync Probe 1") || tt.HasText("Compacted context") {
		t.Fatalf("settled subagents and compaction dividers must be folded in A3 running view, texts=%v", tt.Texts())
	}
	activeSubBtn, okActiveSub := findAccessContaining(tt, "Audit token refresh race across multi-device sync")
	if !okActiveSub || !tt.HasText("Explore") {
		t.Fatalf("expected active subagent with concrete prompt title and Explore tag, ok=%v texts=%v", okActiveSub, tt.Texts())
	}
	thLiveR, okThLive := tt.Find("Let me finish reading adoptStableDeviceID, SyncIncoming, and the ExtensionPolicy tests to verify conflict resolution and device deduplication across reconnect cycles.")
	if !okThLive {
		t.Fatalf("expected live thought preview visible in A3, texts=%v", tt.Texts())
	}
	if !(mainFocusBtn.Bounds.Y < thLiveR.Y && thLiveR.Y < activeSubBtn.Bounds.Y) {
		t.Fatalf("expected strict A3 order mainFocus(%.1f) < liveThought(%.1f) < activeSubagent(%.1f)", mainFocusBtn.Bounds.Y, thLiveR.Y, activeSubBtn.Bounds.Y)
	}
	if tt.HasText(a.msg().AgentStopTaskAction()) {
		t.Fatalf("expected desktop Stop button hidden until hovered in A3, texts=%v", tt.Texts())
	}
	saveSnapshot(t, tt, "timeline-a3-running-light")

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot(t, tt, "timeline-a3-running-dark")

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()

	// Expand "Thinking · 17 steps" -> chronological inline compactions and settled subagents appear BELOW main focus row.
	click(t, tt, "Thinking · 17 steps")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Compacted context") || !tt.HasText("239K → 30.1K · 51s") || !tt.HasText("240K → 30.1K · 14s") {
		t.Fatalf("expected 2-column inline compaction rows inside expanded A3 history, texts=%v", tt.Texts())
	}
	expCompile, okExpCompile := tt.AccessByRole(ui.RoleButton, "Engine Compile · Completed")
	cmp12, okCmp12 := tt.Find("240K → 30.1K · 14s")
	afterExpandMain, _ := tt.AccessByRole(ui.RoleButton, "Thinking · 17 steps")
	if !okExpCompile || !okCmp12 || !(afterExpandMain.Bounds.Y < cmp12.Y && cmp12.Y < expCompile.Bounds.Y) {
		t.Fatalf("expected chronological compactions & settled subagents BELOW main focus row, main=%.1f cmp12=%.1f compile=%.1f", afterExpandMain.Bounds.Y, cmp12.Y, expCompile.Bounds.Y)
	}
	saveSnapshot(t, tt, "timeline-a3-running-expanded-light")

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot(t, tt, "timeline-a3-running-expanded-dark")

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()

	// Scroll down so main focus row comes into view, then collapse back before settling.
	tt.Wheel(600, 400, 0, 900)
	tt.Frame()
	click(t, tt, "Thinking · 17 steps")
	tt.Frame()

	// Complete the active subagent and live thought, and settle with final answer ->
	// single "Worked for ..., 4 subagents" + "· 4 compactions" row with all settled subagents inside.
	sv.Items[len(sv.Items)-2].Completed = true
	sv.Items[len(sv.Items)-2].Status = agentproto.SubagentStatusCompleted
	sv.Items[len(sv.Items)-2].DurationMs = 38_000
	sv.Items[len(sv.Items)-2].Subagents[0].Status = agentproto.SubagentStatusCompleted
	sv.Items[len(sv.Items)-2].Subagents[0].CompletedAtMs = now
	_, snap, _, _ = h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: sess.ID, ParentThreadID: "th-parent", ThreadID: "th-auth",
		Title: "Explore", Role: "Explore", Status: agentproto.SubagentStatusCompleted,
		Prompt: "Audit token refresh race across multi-device sync",
		StartedAtMs: now - 38_000, CompletedAtMs: now,
	})
	a.chatCtrl().ApplyAgentIndex(snap)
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

	workedBtns := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, "Worked for ") {
			workedBtns++
		}
	}
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "Compacted context") || txt == "Engine Compile" {
			t.Fatalf("did not expect compaction divider or settled subagent %q outside collapsed Worked for, texts=%v", txt, tt.Texts())
		}
	}
	if workedBtns != 1 || !tt.HasText("· 4 compactions") {
		t.Fatalf("expected 1 unified Worked for button with · 4 compactions, workedBtns=%d access=%+v texts=%v", workedBtns, tt.AccessAll(), tt.Texts())
	}
	workedSubBtn, okWorkedSub := findAccessContaining(tt, "4 subagents")
	if !okWorkedSub {
		t.Fatalf("expected Worked for row to include '4 subagents', texts=%v access=%+v", tt.Texts(), tt.AccessAll())
	}
	saveSnapshot(t, tt, "timeline-a3-settled-light")

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot(t, tt, "timeline-a3-settled-dark")

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()

	// Expand Worked for -> reveals inline compactions and all 4 subagents interleaved chronologically inside rail.
	tt.ClickAt(workedSubBtn.Bounds.X+16, workedSubBtn.Bounds.Y+workedSubBtn.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Compacted context") || !tt.HasText("239K → 30.1K · 51s") {
		t.Fatalf("expected inline compaction row inside expanded Worked for rail, texts=%v", tt.Texts())
	}
	settledSub, okSettledSub := tt.AccessByRole(ui.RoleButton, "Engine Compile · Completed")
	settledF1, okSettledF1 := findAccessContaining(tt, "Sync Probe 1")
	beforeSub, okBeforeSub := tt.Find("240K → 30.1K · 14s")
	afterSub, okAfterSub := tt.Find("237K → 30K · 45s")
	afterGroup, okAfterGroup := tt.Find("240K → 29K · 23s")
	if !okSettledSub || !okSettledF1 || !okBeforeSub || !okAfterSub || !okAfterGroup {
		t.Fatalf("expected settled subagents between compaction rows, sub=%v f1=%v before=%v afterSub=%v afterGroup=%v",
			okSettledSub, okSettledF1, okBeforeSub, okAfterSub, okAfterGroup)
	}
	if !(beforeSub.Y < settledSub.Bounds.Y && settledSub.Bounds.Y < afterSub.Y &&
		afterSub.Y < settledF1.Bounds.Y && settledF1.Bounds.Y < afterGroup.Y) {
		t.Fatalf("expected settled subagents interleaved chronologically, before=%.1f single=%.1f afterSub=%.1f f1=%.1f afterGroup=%.1f",
			beforeSub.Y, settledSub.Bounds.Y, afterSub.Y, settledF1.Bounds.Y, afterGroup.Y)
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

func TestSettledTurnWithoutReplySurfacesTrailingThoughtAndHint(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("EmptyReplyFallback", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Check empty reply fallback", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "idle", ""
	const trailingThought = "确认理解，我先逐项复述，确保全部改完再回复。"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-empty", Kind: "user", Completed: true, Status: "completed", Text: "全局都扫描下"},
		{ID: "c-1", TurnID: "t-empty", Kind: "commentary", Completed: true, Status: "completed", Text: "我先做全局审计。"},
		{ID: "cmd-1", TurnID: "t-empty", Kind: "command", Completed: true, Status: "completed", Command: "rg -n RenderAgentMarkdown .", DurationMs: 5000},
		{
			ID: "cmp-1", TurnID: "t-empty", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 12000,
			DetailMeta: chat.AgentRenderDetailMeta{CompactedFromTokens: 180_000, CompactedToTokens: 32_000},
		},
		{ID: "th-last", TurnID: "t-empty", Kind: "thought", Completed: true, Status: "completed", ThoughtSummary: trailingThought, DurationMs: 2000},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	workedBtn, okWorked := findAccessContaining(tt, "Worked for ")
	if !okWorked {
		t.Fatalf("expected Worked for disclosure row, texts=%v access=%+v", tt.Texts(), tt.AccessAll())
	}
	if hasAccessContaining(tt, "Ran rg -n RenderAgentMarkdown .") {
		t.Fatalf("expected command step to stay collapsed inside Worked for, texts=%v", tt.Texts())
	}
	if !tt.HasText(trailingThought) {
		t.Fatalf("expected settled empty-reply turn to surface trailing thought below Worked for; texts=%v", tt.Texts())
	}
	noReplyHint := a.msg().AgentNoFinalReplyHint()
	if !tt.HasText(noReplyHint) {
		t.Fatalf("expected %q hint below settled empty-reply turn; texts=%v", noReplyHint, tt.Texts())
	}
	saveSnapshot(t, tt, "settled-no-reply-collapsed")

	// Expanding Worked for keeps the hint without duplicating the trailing thought.
	tt.ClickAt(workedBtn.Bounds.X+16, workedBtn.Bounds.Y+workedBtn.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	saveSnapshot(t, tt, "settled-no-reply-expanded")
	if !hasAccessContaining(tt, "Ran rg -n RenderAgentMarkdown .") {
		t.Fatalf("expected command step inside expanded Worked for, texts=%v", tt.Texts())
	}
	if !tt.HasText(noReplyHint) {
		t.Fatalf("expected %q hint to remain visible when Worked for is expanded; texts=%v", noReplyHint, tt.Texts())
	}
	thoughtOccurrences := 0
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "确认理解，我先逐项复述") {
			thoughtOccurrences++
		}
	}
	if thoughtOccurrences != 1 {
		t.Fatalf("expected trailing thought to render once when Worked for is expanded, got %d; texts=%v", thoughtOccurrences, tt.Texts())
	}

	// Turns with a real assistant reply, standalone /compact, or user_shell must NOT emit extra no-reply hints.
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "u-2", TurnID: "t-ok", Kind: "user", Completed: true, Status: "completed", Text: "Run build"},
		&chat.AgentRenderItem{ID: "cmd-2", TurnID: "t-ok", Kind: "command", Completed: true, Status: "completed", Command: "go build .", DurationMs: 2000},
		&chat.AgentRenderItem{ID: "a-2", TurnID: "t-ok", Kind: "assistant", Completed: true, Status: "completed", Text: "Build succeeded."},
		&chat.AgentRenderItem{ID: "u-3", TurnID: "t-cmp", Kind: "user", Completed: true, Status: "completed", Text: "/compact"},
		&chat.AgentRenderItem{ID: "cmp-3", TurnID: "t-cmp", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 8000},
		&chat.AgentRenderItem{ID: "u-4", TurnID: "t-sh", Kind: "user", Completed: true, Status: "completed", Text: "!git status"},
		&chat.AgentRenderItem{ID: "cmd-4", TurnID: "t-sh", Kind: "command", Source: "user_shell", Completed: true, Status: "completed", Command: "git status"},
	)
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	hintCount := 0
	for _, txt := range tt.Texts() {
		if txt == noReplyHint {
			hintCount++
		}
	}
	if hintCount != 1 {
		t.Fatalf("expected exactly 1 %q hint (only on t-empty), got %d; texts=%v", noReplyHint, hintCount, tt.Texts())
	}
}
