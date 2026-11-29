package main

import (
	chat "kong/internal/ui/chat"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestAgentThoughtBodyFollowsStreamingBottom(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Thought-Follow", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Thought follow", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	lines := make([]string, 60)
	for i := range lines {
		lines[i] = fmt.Sprintf("Thought line %02d with enough words to wrap and overflow the 200pt body.", i)
	}
	item := &chat.AgentRenderItem{
		ID: "th1", TurnID: "t1", Kind: "thought", Completed: false, Status: "running",
		SentAtMs:    tt.Now().Add(-time.Second).UnixMilli(),
		ThoughtText: strings.Join(lines, "\n\n"),
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{item}
	sv.ContentSeq++
	tt.Frame()

	// By default, running thoughts stay a compact single-line header row rather
	// than auto-opening a 200pt drawer.
	var gs *chat.AgentTimelineGroupState
	for k, v := range sv.TimelineGroups {
		if strings.Contains(k, ":think:") {
			gs = v
		}
	}
	if gs != nil && gs.Scroll != nil {
		t.Fatalf("expected live thought body collapsed by default until clicked, got scroll=%+v", gs.Scroll)
	}
	if !tt.HasText("Thinking for 1s") {
		t.Fatalf("expected compact live thought header while collapsed, texts=%v", tt.Texts())
	}
	if tt.HasText("Thought line 59") {
		t.Fatalf("expected thought body hidden while collapsed, texts=%v", tt.Texts())
	}

	// Clicking the live thought header opens the 200pt scroll body and follows the bottom.
	click(t, tt, "Thinking for 1s")
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	tt.Frame()

	gs = nil
	for k, v := range sv.TimelineGroups {
		if strings.Contains(k, ":think:") {
			gs = v
		}
	}
	if gs == nil || gs.Scroll == nil {
		t.Fatalf("expected a thought scroll state after clicking to expand, groups=%v", sv.TimelineGroups)
	}
	if gs.Scroll.MaxY <= 0 {
		t.Fatalf("expected the thought body to overflow, maxY=%.1f", gs.Scroll.MaxY)
	}
	if !gs.PinnedBottom || gs.Scroll.MaxY-gs.Scroll.Y > 1 {
		t.Fatalf("expected the live thought body pinned to the bottom, pinned=%v y=%.1f max=%.1f",
			gs.PinnedBottom, gs.Scroll.Y, gs.Scroll.MaxY)
	}

	info, ok := findAccessContaining(tt, "Thought line 59")
	if !ok {
		t.Fatalf("missing thought body tail, texts=%v", tt.Texts())
	}
	x := info.Bounds.X + info.Bounds.W/2
	y := info.Bounds.Y + info.Bounds.H/2
	tt.Wheel(x, y, 0, -120)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if gs.PinnedBottom {
		t.Fatal("wheel up should unpin the thought body")
	}
	if gs.Scroll.Y >= gs.Scroll.MaxY {
		t.Fatal("wheel up should move the thought body away from the bottom")
	}

	tt.Wheel(x, y, 0, gs.Scroll.MaxY+400)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !gs.PinnedBottom || gs.Scroll.MaxY-gs.Scroll.Y > 1 {
		t.Fatalf("wheel back to bottom should re-pin, pinned=%v y=%.1f max=%.1f",
			gs.PinnedBottom, gs.Scroll.Y, gs.Scroll.MaxY)
	}

	item.ThoughtText += "\n\nNewest thought line that arrived after the wheel settled."
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(160 * time.Millisecond)
	tt.Frame()
	if !gs.PinnedBottom || gs.Scroll.MaxY-gs.Scroll.Y > 1 {
		t.Fatalf("new thought text should stay pinned, pinned=%v y=%.1f max=%.1f",
			gs.PinnedBottom, gs.Scroll.Y, gs.Scroll.MaxY)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "ag-thought-follow.png", tt)
	}
}

func TestAgentStreamingStabilityNoAccordionYoYoOrScrollUnpin(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Stream-Stable", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Stream stability", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(960, 560)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-live"

	// Seed history so the viewport already overflows (MaxY > 0) before the live turn streams.
	for i := 0; i < 6; i++ {
		tid := fmt.Sprintf("t-prev-%d", i)
		sv.Items = append(sv.Items,
			&chat.AgentRenderItem{ID: fmt.Sprintf("u-%d", i), TurnID: tid, Kind: "user", Completed: true, Status: "completed", Text: fmt.Sprintf("Previous question %d about architecture.", i)},
			&chat.AgentRenderItem{ID: fmt.Sprintf("a-%d", i), TurnID: tid, Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Detailed multi-sentence answer explaining how layout and scroll clamping cooperate cleanly across frames without visual jitter."},
		)
	}
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "u-live", TurnID: "t-live", Kind: "user", Completed: true, Status: "completed", Text: "Audit codex_ui.go and fix the streaming jump."},
	)
	sv.ContentSeq++
	tt.Frame()

	assertPinnedAndClamped := func(stage string) {
		t.Helper()
		if !pv.Creating.PinnedBottom {
			t.Fatalf("%s: expected pinnedBottom=true, got false (Y=%.1f MaxY=%.1f hold=%d)", stage, pv.Scroll.Y, pv.Scroll.MaxY, pv.ScrollAnchor.HoldScrollFrames)
		}
		if pv.Scroll.MaxY <= 0 {
			t.Fatalf("%s: expected overflowing timeline MaxY > 0, got %.1f", stage, pv.Scroll.MaxY)
		}
		if pv.Scroll.Y > pv.Scroll.MaxY+1 || pv.Scroll.MaxY-pv.Scroll.Y > 1 {
			t.Fatalf("%s: expected scroll Y clamped at MaxY, got Y=%.1f MaxY=%.1f", stage, pv.Scroll.Y, pv.Scroll.MaxY)
		}
	}
	assertPinnedAndClamped("seeded")

	// 1. Long running thought arrives: stays 1-row collapsed, no 200pt drawer spike.
	maxYBeforeThought := pv.Scroll.MaxY
	th := &chat.AgentRenderItem{
		ID: "th-live", TurnID: "t-live", Kind: "thought", Completed: false, Status: "running",
		SentAtMs:    tt.Now().Add(-2 * time.Second).UnixMilli(),
		ThoughtText: strings.Repeat("Analyzing layout bounds and scroll pinning invariants across frames.\n\n", 15),
	}
	sv.Items = append(sv.Items, th)
	sv.ContentSeq++
	tt.Frame()
	assertPinnedAndClamped("thought-running")
	if delta := pv.Scroll.MaxY - maxYBeforeThought; delta > 60 {
		t.Fatalf("expected collapsed live thought row (<60pt growth), got +%.1fpt", delta)
	}

	// 2. Thought finishes and 3 contiguous tools stream in: no accordion yo-yo.
	th.Completed = true
	th.Status = "completed"
	th.DurationMs = 2000
	for i := 1; i <= 3; i++ {
		sv.Items = append(sv.Items, &chat.AgentRenderItem{
			ID: fmt.Sprintf("cmd-%d", i), TurnID: "t-live", Kind: "command",
			Command:   fmt.Sprintf("/bin/zsh -lc 'cat file%d.go'", i),
			Completed: i < 3, Status: map[bool]string{true: "completed", false: "running"}[i < 3],
			DurationMs: 400,
			Actions:    []agentproto.CommandActionMeta{{Kind: "read", Name: fmt.Sprintf("file%d.go", i), Path: fmt.Sprintf("file%d.go", i)}},
		})
		sv.ContentSeq++
		tt.Frame()
		tt.Advance(40 * time.Millisecond)
		tt.Frame()
		assertPinnedAndClamped(fmt.Sprintf("tool-%d", i))
	}
	sv.Items[len(sv.Items)-1].Completed = true
	sv.Items[len(sv.Items)-1].Status = "completed"

	// 3. Final answer streams across multiple line-wrapping chunks + intermediate word-reveal frames.
	ans := &chat.AgentRenderItem{
		ID: "a-live", TurnID: "t-live", Kind: "assistant", Phase: "final_answer",
		Completed: false, Status: "running",
	}
	sv.Items = append(sv.Items, ans)
	chunks := []string{
		"First paragraph of the answer streaming live with enough prose to wrap across multiple lines cleanly. ",
		"Second sentence extends the paragraph further so word-by-word reveal crosses another line wrap boundary without unpinning. ",
		"\n\n- Bullet one explaining the compact 12.5pt trace hierarchy.\n- Bullet two verifying the 22pt reserved footer height.",
	}
	for ci, ch := range chunks {
		ans.Text += ch
		sv.ContentSeq++
		tt.Frame()
		assertPinnedAndClamped(fmt.Sprintf("chunk-%d-initial", ci))
		for step := 0; step < 6; step++ {
			tt.Advance(45 * time.Millisecond)
			tt.Frame()
			assertPinnedAndClamped(fmt.Sprintf("chunk-%d-reveal-%d", ci, step))
		}
	}

	// 4. Stream completes and reveals footer: constant 22pt footer slot causes 0pt jump!
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	maxYBeforeComplete := pv.Scroll.MaxY
	ans.Completed = true
	ans.Status = "completed"
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	assertPinnedAndClamped("completed")
	if diff := pv.Scroll.MaxY - maxYBeforeComplete; diff < -1 || diff > 1 {
		t.Fatalf("expected 0pt footer pop-in jump on stream completion, got MaxY delta %.2fpt", diff)
	}
}

func TestAgentInterleavedThoughtToolWorkBlockAggregation(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("codesandbox-releasetools", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Full page audit", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(980, 860)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	clientPath := filepath.Join(h.repoDir, "codesandbox/web/src/api/client.ts")
	exitOne := int32(1)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-audit"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-audit", TurnID: "t-audit", Kind: "user", Completed: true, Status: "completed", Text: "继续深度看看全部页面"},
		{ID: "th-0", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 3000, ThoughtText: "规划路由列表与数据入口巡检顺序。"},
		{ID: "cm-1", TurnID: "t-audit", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", Text: "开始全页面深度巡检。先枚举全部路由和当前可用的数据入口，再逐页看真实渲染，边看边修。"},

		// Phase 1: 11 interleaved thought + tool items, including duplicate reads of client.ts and 1 exit-code-1 command.
		{ID: "th-1", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1000, ThoughtText: "先查看路由配置。"},
		{
			ID: "cmd-r1", TurnID: "t-audit", Kind: "command", Completed: true, Status: "completed", DurationMs: 180,
			Command: "sed -n '1,80p' codesandbox/web/src/api/client.ts",
			Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: clientPath, Name: "client.ts"}},
			Output:  "export async function fetchSpaces() {}",
		},
		{ID: "th-2", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1000, ThoughtText: "继续核对 client.ts 后半段鉴权逻辑。"},
		{
			ID: "cmd-r2", TurnID: "t-audit", Kind: "command", Completed: true, Status: "completed", DurationMs: 160,
			Command: "sed -n '81,160p' codesandbox/web/src/api/client.ts",
			Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: clientPath, Name: "client.ts"}},
			Output:  "export async function fetchSessions() {}",
		},
		{ID: "th-3", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2000, ThoughtText: "启动浏览器脚本探查入口。"},
		{
			ID: "cmd-b1", TurnID: "t-audit", Kind: "command", Completed: true, Status: "completed", DurationMs: 900,
			Command: "/bin/zsh -lc \"keel-browser nodejs <<'JS'\n\"'console.log(`${location.href}`);'\"\nJS\"",
			Output:  "http://localhost:3000",
		},
		{ID: "th-4", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2000, ThoughtText: "检查未登录态跳转。"},
		{
			ID: "cmd-bfail", TurnID: "t-audit", Kind: "command", Completed: true, Status: "failed", DurationMs: 600, ExitCode: &exitOne,
			Command: "/bin/zsh -lc 'keel-browser nodejs <<JS\nthrow new Error(\"empty workspace\")\nJS'",
			Output:  "Error: empty workspace",
		},
		{ID: "th-5", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 4000, ThoughtText: "切换到有真实会话的工作区。"},
		{
			ID: "cmd-b2", TurnID: "t-audit", Kind: "command", Completed: true, Status: "completed", DurationMs: 700,
			Command: "/bin/zsh -lc 'keel-browser switch-workspace workspace.example.com'",
			Output:  "switched",
		},

		{ID: "cm-2", TurnID: "t-audit", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", Text: "改用真实工作区 `workspace.example.com` 巡检，这里才有真实会话、自动化和任务数据。先跑一轮顶层页面。"},

		// Phase 2: interleaved thought + screenshot inspections + rg search.
		{ID: "th-6", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1000, ThoughtText: "检查 spaces 截图。"},
		{ID: "img-1", TurnID: "t-audit", Kind: "image_view", Completed: true, Status: "completed", DurationMs: 200, Query: "/tmp/audit-spaces.png"},
		{ID: "th-7", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2000, ThoughtText: "检查 cowork 截图。"},
		{ID: "img-2", TurnID: "t-audit", Kind: "image_view", Completed: true, Status: "completed", DurationMs: 200, Query: "/tmp/audit-cowork.png"},
		{ID: "th-8", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 3000, ThoughtText: "检查 sessions 截图与耗时格式化。"},
		{ID: "img-3", TurnID: "t-audit", Kind: "image_view", Completed: true, Status: "completed", DurationMs: 200, Query: "/tmp/audit-sessions.png"},
		{
			ID: "cmd-rg", TurnID: "t-audit", Kind: "command", Completed: true, Status: "completed", DurationMs: 350,
			Command: "rg -n 'elapsedFull|耗时' web/src/ui",
			Actions: []agentproto.CommandActionMeta{{Kind: "search", Query: "elapsedFull|耗时", Path: filepath.Join(h.repoDir, "web/src/ui")}},
			Output:  "web/src/ui/format.ts:12:elapsedFull",
		},

		{ID: "cm-3", TurnID: "t-audit", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", Text: "顶层页看完，开始看设置、接入和运维页。同步抓图并记录溢出与错误。"},

		// Phase 3: live running work block at the tail of the turn.
		{ID: "th-9", TurnID: "t-audit", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2000, ThoughtText: "打开设置页抓图。"},
		{
			ID: "cmd-live-1", TurnID: "t-audit", Kind: "command", Completed: true, Status: "completed", DurationMs: 500,
			Command: "/bin/zsh -lc 'keel-browser goto /settings'",
			Output:  "200 OK",
		},
		{
			ID: "cmd-live-2", TurnID: "t-audit", Kind: "command", Completed: false, Status: "running",
			Command: "/bin/zsh -lc \"keel-browser nodejs <<'JS'\n\"'console.log(`${document.title}`);'\"\nJS\"",
		},
	}

	// Verify group structure: 7 clean timeline groups instead of 24+ alternating rows.
	groups := chat.BuildAgentTimelineGroups(sv.Items[1:])
	wantKinds := []chat.AgentTimelineGroupKind{
		chat.AgentTimelineThinking,
		chat.AgentTimelineText,
		chat.AgentTimelineTools,
		chat.AgentTimelineText,
		chat.AgentTimelineTools,
		chat.AgentTimelineText,
		chat.AgentTimelineTools,
	}
	if len(groups) != len(wantKinds) {
		t.Fatalf("buildCodexTimelineGroups len = %d, want %d", len(groups), len(wantKinds))
	}
	for i, wk := range wantKinds {
		if groups[i].Kind != wk {
			t.Fatalf("group[%d].kind = %v, want %v", i, groups[i].Kind, wk)
		}
	}

	// Verify duplicate reads of client.ts count as 1 explored file, ignoring thoughts.
	r1, c1, e1 := chat.AgentToolGroupCounts(groups[2].Items)
	if r1 != 1 || c1 != 3 || e1 != 0 {
		t.Fatalf("Phase 1 counts = (reads=%d, cmds=%d, edits=%d), want (1, 3, 0)", r1, c1, e1)
	}

	sv.ContentSeq++
	tt.Frame()

	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		writeRender(t, renderDir, "ag-stream-aggregated-light.png", tt)
	}

	// While streaming, individual completed child steps stay collapsed inside their phase work block.
	for _, noisy := range []string{
		"已思考 1s",
		"已读取 codesandbox/web/src/api/client.ts",
		"已查看图片 /tmp/audit-spaces.png",
		"/bin/zsh",
	} {
		if tt.HasText(noisy) {
			t.Fatalf("did not expect ungrouped noisy row %q while streaming; texts=%v", noisy, tt.Texts())
		}
	}

	// Phase 1 collapsed summary deduplicates client.ts (1 file, 3 commands) and surfaces Exit code 1 badge.
	phase1Summary := "已查看 1 个文件, 运行了 3 条命令"
	if !tt.HasText(phase1Summary) {
		t.Fatalf("expected aggregated Phase 1 summary %q, texts=%v", phase1Summary, tt.Texts())
	}
	if !tt.HasText("退出码 1") {
		t.Fatalf("expected collapsed Phase 1 summary to surface '退出码 1' failure badge, texts=%v", tt.Texts())
	}

	// Live tail block strips shlex /bin/zsh -lc wrapper and shows step count for non-thought tools only (2 steps).
	liveLabel := "正在执行 keel-browser nodejs <<'JS' · 2 步"
	if _, ok := tt.AccessByRole(ui.RoleButton, liveLabel); !ok {
		t.Fatalf("expected live work block button %q, texts=%v", liveLabel, tt.Texts())
	}

	// When cmd-live-2 finishes and a new micro-thought starts, the SAME live row morphs to thinking without adding a new group.
	sv.Items[len(sv.Items)-1].Completed = true
	sv.Items[len(sv.Items)-1].Status = "completed"
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "th-10", TurnID: "t-audit", Kind: "thought", Completed: false, Status: "running",
		SentAtMs:       tt.Now().Add(-2 * time.Second).UnixMilli(),
		ThoughtSummary: "核对运维页表格溢出",
	})
	sv.ContentSeq++
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "思考 2s · 2 步"); !ok {
		t.Fatalf("expected tail thinking morph on same live work block ('思考 2s · 2 步'), texts=%v", tt.Texts())
	}

	// Clicking Phase 1's collapsed summary expands interleaved thoughts and tools in strict chronological Y order.
	phase1Btn, ok := tt.AccessByRole(ui.RoleButton, phase1Summary+" · 5 步")
	if !ok {
		t.Fatalf("missing Phase 1 button, texts=%v", tt.Texts())
	}
	tt.ClickAt(phase1Btn.Bounds.X+24, phase1Btn.Bounds.Y+phase1Btn.Bounds.H/2)
	tt.Frame()

	thRow, ok1 := tt.AccessByRole(ui.RoleButton, "已思考 1s")
	readRow, ok2 := tt.AccessByRole(ui.RoleButton, "已读取 codesandbox/web/src/api/client.ts")
	runRow, ok3 := tt.AccessByRole(ui.RoleButton, "已执行 keel-browser nodejs <<'JS'")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("expected expanded chronological rows inside Phase 1 (ok=%v,%v,%v), texts=%v", ok1, ok2, ok3, tt.Texts())
	}
	if !(thRow.Bounds.Y < readRow.Bounds.Y && readRow.Bounds.Y < runRow.Bounds.Y) {
		t.Fatalf("expected chronological vertical order Y(thought)=%.1f < Y(read)=%.1f < Y(run)=%.1f",
			thRow.Bounds.Y, readRow.Bounds.Y, runRow.Bounds.Y)
	}
	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		writeRender(t, renderDir, "ag-stream-phase1-expanded-light.png", tt)
	}
}

func TestAgentIsRichCommentary(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{
			name: "empty",
			text: "   ",
			want: false,
		},
		{
			name: "short english note",
			text: "Checked 4 files and starting the settings audit next.",
			want: false,
		},
		{
			name: "short zh progress note",
			text: "开始全页面深度巡检。先枚举全部路由和当前可用的数据入口，再逐页看真实渲染，边看边修。",
			want: false,
		},
		{
			name: "code fence comment is not markdown heading or table",
			text: "```sh\n# shell comment\necho \"a | b | c\"\n```",
			want: false,
		},
		{
			name: "markdown table report",
			text: "| 页面 | 状态 | 说明 |\n| --- | :---: | --- |\n| Spaces | 正常 | 无溢出 |\n| Cowork | 正常 | 列表稳定 |",
			want: true,
		},
		{
			name: "headed report above threshold",
			text: "## 顶层页面巡检小结\n\n" + strings.Repeat("已完成顶层路由与组件的布局核对，状态正常。", 8),
			want: true,
		},
		{
			name: "multi-bullet report above threshold",
			text: "- 第一项：" + strings.Repeat("核对空间管理页与会话侧栏在窄视口下的对齐细节；", 4) + "\n" +
				"- 第二项：" + strings.Repeat("检查自动化任务卡片与状态徽章在暗色主题下的对比度；", 4) + "\n" +
				"- 第三项：" + strings.Repeat("验证编排模板页与日志面板的滚动恢复与空态展示。", 4),
			want: true,
		},
		{
			name: "long continuous prose",
			text: strings.Repeat("The patrol verified every top-level route and recorded zero layout regressions. ", 12),
			want: true,
		},
	}
	for _, tc := range cases {
		if got := chat.AgentIsRichCommentary(tc.text); got != tc.want {
			t.Fatalf("%s: codexIsRichCommentary() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAgentMinimalStreamingMode(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Developer.MinimalStream = true
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Minimal-Stream-Audit", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "继续深度看看全部页面", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(960, 760)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-min"

	exitOne := int32(1)
	clientPath := filepath.Join(h.repoDir, "web/src/api/client.ts")
	note1 := "开始全页面深度巡检。先枚举全部路由和当前可用的数据入口，再逐页看真实渲染。"
	note2 := "改用真实工作区 workspace.example.com 巡检，这里才有真实会话、自动化和任务数据。"
	richTable := "### 顶层页面阶段巡检结果\n\n| 页面 | 截图 | 结论 |\n| --- | --- | --- |\n| Spaces | `/tmp/audit-spaces.png` | 布局正常 |\n| Cowork | `/tmp/audit-cowork.png` | 响应正常 |"
	note3 := "顶层页看完，开始看设置、接入和运维页。同步抓图并记录溢出与错误。"

	// Stage 1: First short note + completed thought/read/failed command + running command.
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "t-min", Kind: "user", Text: "继续深度看看全部页面", Completed: true, Status: "completed"},
		{ID: "th-1", TurnID: "t-min", Kind: "thought", Completed: true, Status: "completed", DurationMs: 3000, ThoughtSummary: "规划巡检顺序"},
		{ID: "cm-1", TurnID: "t-min", Kind: "assistant", Phase: "commentary", Text: note1, Completed: true, Status: "completed"},
		{ID: "th-2", TurnID: "t-min", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2000, ThoughtSummary: "读取 API 客户端"},
		{
			ID: "cmd-read-1", TurnID: "t-min", Kind: "command", Completed: true, Status: "completed", DurationMs: 1000,
			Command: "sed -n '1,80p' web/src/api/client.ts",
			Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: clientPath, Name: "client.ts"}},
		},
		{
			ID: "cmd-fail-1", TurnID: "t-min", Kind: "command", Completed: true, Status: "failed", DurationMs: 2000,
			Command: "keel-browser probe", ExitCode: &exitOne,
		},
		{
			ID: "cmd-run-1", TurnID: "t-min", Kind: "command", Completed: false, Status: "running",
			Command: "keel-browser top-pages",
		},
	}
	sv.ContentSeq++
	tt.Frame()

	// Note 1 is the latest commentary, so it stays visible inline; no folded header yet.
	if !tt.HasText(note1) {
		t.Fatalf("expected latest commentary note1 visible inline, texts=%v", tt.Texts())
	}
	if tt.HasText("条进展") {
		t.Fatalf("expected no folded updates row when only 1 commentary exists, texts=%v", tt.Texts())
	}
	// Completed tools and thoughts are hidden while streaming in minimal mode.
	if tt.HasText("已思考 3s") || tt.HasText("web/src/api/client.ts") || tt.HasText("keel-browser probe") {
		t.Fatalf("expected completed thoughts and tools hidden in minimal stream mode, texts=%v", tt.Texts())
	}
	if !tt.HasText("正在执行 keel-browser top-pages") || !tt.HasText("退出码 1") {
		t.Fatalf("expected single live status row with failure badge, texts=%v", tt.Texts())
	}
	foundStepsAccess := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "· 3 步") {
			foundStepsAccess = true
			break
		}
	}
	if !foundStepsAccess {
		t.Fatalf("expected accessibility label on live status row to carry 3 steps, access=%v", tt.AccessAll())
	}

	// Stage 2: Second short note + rich Markdown table report + third short note + more tools.
	sv.Items[len(sv.Items)-1].Completed = true
	sv.Items[len(sv.Items)-1].Status = "completed"
	sv.Items[len(sv.Items)-1].DurationMs = 10000
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "cm-2", TurnID: "t-min", Kind: "assistant", Phase: "commentary", Text: note2, Completed: true, Status: "completed"},
		&chat.AgentRenderItem{
			ID: "img-1", TurnID: "t-min", Kind: "image_view", Query: "/tmp/audit-spaces.png",
			Completed: true, Status: "completed", DurationMs: 4000,
		},
		&chat.AgentRenderItem{ID: "cm-rich", TurnID: "t-min", Kind: "assistant", Phase: "commentary", Text: richTable, Completed: true, Status: "completed"},
		&chat.AgentRenderItem{
			ID: "img-2", TurnID: "t-min", Kind: "image_view", Query: "/tmp/audit-cowork.png",
			Completed: true, Status: "completed", DurationMs: 5000,
		},
		&chat.AgentRenderItem{ID: "cm-3", TurnID: "t-min", Kind: "assistant", Phase: "commentary", Text: note3, Completed: true, Status: "completed"},
		&chat.AgentRenderItem{ID: "th-3", TurnID: "t-min", Kind: "thought", Completed: true, Status: "completed", DurationMs: 15000, ThoughtSummary: "准备检查设置与运维页"},
		&chat.AgentRenderItem{
			ID: "cmd-live-final", TurnID: "t-min", Kind: "command", Completed: false, Status: "running",
			Command: "/bin/zsh -lc \"keel-browser nodejs <<'JS'\nconsole.log(1)\nJS\"",
		},
	)
	sv.ContentSeq++
	tt.Frame()

	// Note 1 and Note 2 are older short notes -> folded into "工作了 42s · 2 条进展"!
	if !tt.HasText("工作了 42s · 2 条进展") {
		t.Fatalf("expected folded progress updates row '工作了 42s · 2 条进展', texts=%v", tt.Texts())
	}
	if tt.HasText(note1) || tt.HasText(note2) {
		t.Fatalf("expected superseded short notes folded out of main stream, texts=%v", tt.Texts())
	}
	// Rich Markdown table report AND latest short note3 both remain visible inline!
	if !tt.HasText("顶层页面阶段巡检结果") || !tt.HasText("Spaces") || !tt.HasText(note3) {
		t.Fatalf("expected rich table report and latest note3 visible inline, texts=%v", tt.Texts())
	}
	// Completed tools stay hidden; bottom shows 1 live status row with 6 total tool steps.
	if tt.HasText("已查看图片 /tmp/audit-spaces.png") || tt.HasText("已思考 15s") {
		t.Fatalf("expected completed image_view and thought hidden in minimal mode, texts=%v", tt.Texts())
	}
	ephLabel := "正在执行 keel-browser nodejs <<'JS' · 6 步"
	ephBtn, ok := tt.AccessByRole(ui.RoleButton, ephLabel)
	if !ok {
		t.Fatalf("expected bottom live ephemeral status button %q, texts=%v", ephLabel, tt.Texts())
	}

	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		writeRender(t, renderDir, "ag-minimal-stream-live-light.png", tt)
	}

	// Clicking "工作了 42s · 2 条进展" expands the 2 folded progress notes in place, then collapses cleanly.
	updatesBtn, ok := tt.AccessByRole(ui.RoleButton, "工作了 42s · 2 条进展")
	if !ok {
		t.Fatalf("missing folded updates button, texts=%v", tt.Texts())
	}
	tt.ClickAt(updatesBtn.Bounds.X+24, updatesBtn.Bounds.Y+updatesBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(note1) || !tt.HasText(note2) {
		t.Fatalf("expected folded short notes visible after clicking updates header, texts=%v", tt.Texts())
	}
	updatesBtn, _ = tt.AccessByRole(ui.RoleButton, "工作了 42s · 2 条进展")
	tt.ClickAt(updatesBtn.Bounds.X+24, updatesBtn.Bounds.Y+updatesBtn.Bounds.H/2)
	tt.Frame()
	if tt.HasText(note1) || tt.HasText(note2) {
		t.Fatalf("expected short notes hidden again after collapsing updates header, texts=%v", tt.Texts())
	}

	// Clicking the bottom ephemeral status row peeks at all underlying thought/tool steps on demand, then collapses.
	ephBtn, ok = tt.AccessByRole(ui.RoleButton, ephLabel)
	if !ok {
		t.Fatalf("missing ephemeral status button before expand")
	}
	tt.ClickAt(ephBtn.Bounds.X+24, ephBtn.Bounds.Y+ephBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("已读取 web/src/api/client.ts") || !tt.HasText("已查看图片 /tmp/audit-spaces.png") {
		t.Fatalf("expected underlying tool steps revealed when clicking ephemeral row, texts=%v", tt.Texts())
	}
	ephBtn, _ = tt.AccessByRole(ui.RoleButton, ephLabel)
	tt.ClickAt(ephBtn.Bounds.X+24, ephBtn.Bounds.Y+ephBtn.Bounds.H/2)
	tt.Frame()

	// Stage 3: Turn finishes with final_answer. Settles into "工作了 45s", keeps standalone rich report visible, and leaves 0 idle frames.
	sv.Items[len(sv.Items)-1].Completed = true
	sv.Items[len(sv.Items)-1].Status = "completed"
	sv.Items[len(sv.Items)-1].DurationMs = 3000
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "ans-1", TurnID: "t-min", Kind: "assistant", Phase: "final_answer",
		Text: "全页面深度巡检已完成，阶段汇总详见上方表格。", Completed: true, Status: "completed",
	})
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.ContentSeq++
	tt.Frame()

	if !tt.HasText("工作了 45s") {
		t.Fatalf("expected settled '工作了 45s' summary after turn completion, texts=%v", tt.Texts())
	}
	if !tt.HasText("顶层页面阶段巡检结果") || !tt.HasText("全页面深度巡检已完成，阶段汇总详见上方表格。") {
		t.Fatalf("expected standalone rich table report and final answer both visible after settle, texts=%v", tt.Texts())
	}
	if tt.HasText(note3) {
		t.Fatalf("expected short progress note3 folded into Worked for 45s on turn completion, texts=%v", tt.Texts())
	}
	if tt.FramePending() {
		t.Fatal("expected zero pending animation frames at rest after minimal stream settles with motionOff")
	}

	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		writeRender(t, renderDir, "ag-minimal-stream-settled-light.png", tt)
	}

	// Expanding "工作了 45s" reveals all historical thoughts, tools, and short notes with zero duplicate panics.
	workedRect, ok := tt.Find("工作了 45s")
	if !ok {
		t.Fatalf("missing settled '工作了 45s' text node, texts=%v", tt.Texts())
	}
	tt.ClickAt(workedRect.X+12, workedRect.Y+workedRect.H/2)
	tt.Frame()
	if !tt.HasText(note1) || !tt.HasText(note2) || !tt.HasText(note3) || !tt.HasText("顶层页面阶段巡检结果") {
		t.Fatalf("expected full history + standalone rich report visible after expanding Worked for 45s, texts=%v", tt.Texts())
	}
}
