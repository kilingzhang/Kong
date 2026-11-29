package main

import (
	chat "kong/internal/ui/chat"
	"fmt"
	"image/color"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestAgentTimelineAntigravityParityAndStateMachine(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Developer.MinimalStream = true
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Timeline Parity", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1240, 780)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	// 1. Empty running turn renders pure flush-left "Working".
	t0 := tt.Now()
	sv.Status = "running"
	sv.ActiveTurnID = "t1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", SentAtMs: t0.UnixMilli(), Text: "Check git status and recent commits"},
	}
	sv.ContentSeq++
	tt.Frame()
	if !tt.HasText("Working") {
		t.Fatalf("expected pure 'Working' live label on empty active turn, texts=%v", tt.Texts())
	}

	// 2. Fresh running thought (<1s) shows bare "Thinking", then transitions to "Thinking for 2s".
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "th1", TurnID: "t1", Kind: "thought", Completed: false, Status: "running",
		SentAtMs: tt.Now().UnixMilli(), ThoughtSummary: "Planning git inspection",
	})
	sv.ContentSeq++
	tt.Frame()
	if !tt.HasText("Thinking") || tt.HasText("Thinking for") {
		t.Fatalf("expected bare 'Thinking' during first second, texts=%v", tt.Texts())
	}
	tt.Advance(2100 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Thinking for 2s") {
		t.Fatalf("expected 'Thinking for 2s' after 2.1s, texts=%v", tt.Texts())
	}

	// 3. Running tool displays live elapsed seconds beside inline-hug row; expanding shows children cleanly.
	sv.Items[1].Completed = true
	sv.Items[1].Status = "completed"
	sv.Items[1].DurationMs = 2000
	gitStatusOut := strings.Join([]string{
		" M agent_ui.go",
		" M agent_tool_cards.go",
		" M agent_label_motion.go",
		"?? agent_timeline_antigravity_test.go",
		" M locales/en.json",
		" M locales/zh-Hans.json",
		" M design_tokens.go",
		" M typography.go",
		" M preferences.go",
		" M agent_client.go",
		" M agent_composer_smart.go",
		" M agent_turn_meta.go",
		" M internal/agentsvc/service.go",
		" M internal/kongd/server.go",
		" M layout.go",
		" M themes.go",
	}, "\n")
	gitLogOut := strings.Join([]string{
		"32227f6 (HEAD -> main) fix(orchestrator): inject immediate handoff directive",
		"4243054 fix(ui): show concise Feature description on Orchestrator picker row",
		"4f4439b fix(orchestrator): strip leaked internal prompts",
		"98eb334 feat(agentsvc): generate warm agent-authored handoff",
		"7103bc9 perf(orchestrator): drop duplicate in-thread handoffs",
	}, "\n")
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{
			ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed",
			SentAtMs: t0.Add(2200 * time.Millisecond).UnixMilli(), DurationMs: 1500,
			Command: "git status --short", Cwd: h.repoDir, Output: gitStatusOut,
		},
		&chat.AgentRenderItem{
			ID: "cmd2", TurnID: "t1", Kind: "command", Completed: false, Status: "running",
			SentAtMs: t0.Add(3700 * time.Millisecond).UnixMilli(),
			Command:  "git log --max-count=5 --oneline", Cwd: h.repoDir,
		},
	)
	sv.ContentSeq++
	tt.Advance(5900 * time.Millisecond) // total ~8s elapsed
	tt.Frame()
	if !tt.HasText("Running git log --max-count=5 --oneline") || !tt.HasText("8s") {
		t.Fatalf("expected live command label and 8s timer, texts=%v", tt.Texts())
	}

	// Verify inline-hug width: running disclosure button must NOT span full 840pt column.
	var runBtn ui.AccessInfo
	foundRun := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "Running git log --max-count=5 --oneline") {
			runBtn = info
			foundRun = true
			break
		}
	}
	if !foundRun {
		t.Fatalf("missing running command disclosure button, access=%v", tt.AccessAll())
	}
	if runBtn.Bounds.W >= 600 {
		t.Fatalf("expected inline-hug width (<600pt) for running row, got %.1f", runBtn.Bounds.W)
	}

	// Capture running snapshot if KONG_RENDER_DIR is set.
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		writeRender(t, dir, "timeline-parity-running.png", tt)
	}

	// 4. All tools finish before answer arrives: header immediately flips to past-tense summary (no stale Running),
	//    and expanding shows completed commands + quiet "Working" indicator underneath.
	sv.Items[3].Completed = true
	sv.Items[3].Status = "completed"
	sv.Items[3].DurationMs = 1500 // Note: sum of durations is only 5s (< 8s live timer!)
	sv.Items[3].Output = gitLogOut
	sv.ContentSeq++
	tt.Frame()
	if tt.HasText("Running git log") {
		t.Fatalf("expected stale Running header cleared once all tools completed, texts=%v", tt.Texts())
	}
	if tt.HasText("Working") {
		t.Fatalf("expected collapsed completed group not to bounce trailing Working before expand, texts=%v", tt.Texts())
	}

	// User manually expands the group before final answer arrives.
	var grpBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "Ran 2 commands") {
			grpBtn = info
			break
		}
	}
	if grpBtn.Bounds.W <= 0 {
		t.Fatalf("expected past-tense 'Ran 2 commands' group header, access=%v", tt.AccessAll())
	}
	tt.ClickAt(grpBtn.Bounds.X+grpBtn.Bounds.W/2, grpBtn.Bounds.Y+grpBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Ran git status --short") || !tt.HasText("Ran git log --max-count=5 --oneline") {
		t.Fatalf("expected both command rows visible after expanding group, texts=%v", tt.Texts())
	}
	if !tt.HasText("Working") {
		t.Fatalf("expected quiet Working tail once group is expanded while awaiting answer, texts=%v", tt.Texts())
	}

	// 5. Turn finishes:
	//    - Manual expand MUST be preserved (never slammed shut!)
	//    - Duration MUST NOT regress from 8s back to 5s!
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Disclosures.TurnDurationMs["t1"] = 5000 // Backend reported shorter duration than live 8s clock
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer",
		Completed: true, Status: "completed",
		Text: "Checked the repository status and recent commits:\n\n1. **Working tree**: 16 modified/untracked files across timeline and locales.\n2. **Recent commits**: latest commit is `32227f6` on `main`.",
	})
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	if !tt.HasText("Worked for 8s") {
		t.Fatalf("expected settled duration to hold high-water 8s (no backwards jump to 5s), texts=%v", tt.Texts())
	}
	if !tt.HasText("Ran git status --short") || !tt.HasText("Ran git log --max-count=5 --oneline") {
		t.Fatalf("expected manually expanded trace to stay open when turn settled, texts=%v", tt.Texts())
	}

	// 6. Multi-card simultaneous open + two-part direct-scrollable Shell card (~/dir $ cmd + stdout, no Show more bar).
	click(t, tt, "Ran git status --short")
	click(t, tt, "Ran git log --max-count=5 --oneline")
	if !tt.HasText(" M agent_ui.go") || !tt.HasText("32227f6 (HEAD -> main)") {
		t.Fatalf("expected both shell cards open simultaneously with direct output, texts=%v", tt.Texts())
	}
	if tt.HasText("Show ") {
		t.Fatalf("did not expect 'Show more' bar on directly scrollable shell card, texts=%v", tt.Texts())
	}

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		writeRender(t, dir, "timeline-parity-expanded-cards.png", tt)
	}

	// 7. Add a second turn so left-edge turn minimap dots appear and jump smoothly to turn 1.
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{
			ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed",
			SentAtMs: tt.Now().UnixMilli(), Text: "Summarize the diff cleanly",
		},
		&chat.AgentRenderItem{
			ID: "a2", TurnID: "t2", Kind: "assistant", Phase: "final_answer",
			Completed: true, Status: "completed",
			Text: "All timeline disclosure rows now use inline-hug geometry, stepped indentation without vertical rails, direct-scrollable shell cards, and a left-edge turn minimap.",
		},
	)
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	dot1, okDot := tt.AccessByRole(ui.RoleButton, "Check git status and recent commits")
	if !okDot {
		t.Fatalf("expected left-edge minimap dot for turn 1, access=%v", tt.AccessAll())
	}
	if dot1.Bounds.X < pv.MdLayout.ChatViewportBounds.X || dot1.Bounds.X > pv.MdLayout.ChatViewportBounds.X+36 {
		t.Fatalf("expected minimap dot near chat pane left edge [%.1f..%.1f], got X=%.1f", pv.MdLayout.ChatViewportBounds.X, pv.MdLayout.ChatViewportBounds.X+36, dot1.Bounds.X)
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		writeRender(t, dir, "timeline-parity-settled-light.png", tt)
		tt.SetDark(true)
		a.prefs.Interface.Scheme = 2
		tt.Frame()
		writeRender(t, dir, "timeline-parity-settled-dark.png", tt)
		tt.SetDark(false)
		a.prefs.Interface.Scheme = 1
		tt.Frame()
	}

	tt.ClickAt(dot1.Bounds.X+dot1.Bounds.W/2, dot1.Bounds.Y+dot1.Bounds.H/2)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatal("expected clicking turn 1 minimap dot to unpin bottom")
	}
	if tt.FramePending() {
		t.Fatal("expected zero idle frames at rest")
	}
}

type desktopVideoRec struct {
	t        *testing.T
	tt       *ui.Tester
	cmd      *exec.Cmd
	stdin    *os.File
	w, h     int
	scale    float32
	curX     float32
	curY     float32
	hasCur   bool
	clickT   int
	frameBuf []byte
	frames   int
}

func startDesktopTimelineVideo(t *testing.T, tt *ui.Tester, outPath string, logicalW, logicalH int, scale float32) *desktopVideoRec {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	tt.SetSize(logicalW, logicalH)
	tt.SetScale(scale)
	pw := int(math.Round(float64(logicalW) * float64(scale)))
	ph := int(math.Round(float64(logicalH) * float64(scale)))
	if pw%2 != 0 {
		pw++
	}
	if ph%2 != 0 {
		ph++
	}
	cmd := exec.Command("ffmpeg",
		"-y",
		"-loglevel", "error",
		"-f", "rawvideo",
		"-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", pw, ph),
		"-r", "30",
		"-i", "pipe:0",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "18",
		"-pix_fmt", "yuv420p",
		"-movflags", "+faststart",
		outPath,
	)
	pipeR, pipeW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = pipeR
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		_ = pipeR.Close()
		_ = pipeW.Close()
		t.Fatal(err)
	}
	_ = pipeR.Close()
	return &desktopVideoRec{
		t:        t,
		tt:       tt,
		cmd:      cmd,
		stdin:    pipeW,
		w:        pw,
		h:        ph,
		scale:    scale,
		frameBuf: make([]byte, pw*ph*4),
	}
}

func drawDesktopPointer(buf []byte, w, h int, fx, fy, scale float32, clickT int) {
	cx := int(math.Round(float64(fx * scale)))
	cy := int(math.Round(float64(fy * scale)))
	if clickT > 0 {
		p := 1 - float32(clickT)/10.0
		rad := int(math.Round(float64((8 + 14*p) * scale)))
		a := uint8(math.Round(float64(130 * (1 - p))))
		drawCircle(buf, w, h, cx, cy, rad, max(1, rad-int(2*scale)), color.RGBA{R: 204, G: 95, B: 67, A: a / 3}, color.RGBA{R: 204, G: 95, B: 67, A: a})
	}
	// Clean macOS-like arrow cursor silhouette.
	s := float64(scale)
	maxRow := int(math.Round(17 * s))
	for dy := 0; dy <= maxRow; dy++ {
		ndy := float64(dy) / s
		var maxX float64
		if ndy <= 12.5 {
			maxX = ndy * 0.85
		} else {
			maxX = (17.0 - ndy) * 1.15
		}
		endX := int(math.Round(maxX * s))
		for dx := 0; dx <= endX; dx++ {
			isEdge := dx == 0 || dx >= endX-1 || dy == 0 || dy >= maxRow-1
			col := color.RGBA{R: 22, G: 24, B: 30, A: 245}
			if isEdge {
				col = color.RGBA{R: 255, G: 255, B: 255, A: 240}
			}
			blendPx(buf, w, h, cx+dx, cy+dy, col)
		}
	}
}

func (r *desktopVideoRec) step(frames int) {
	for i := 0; i < frames; i++ {
		r.tt.Advance(33 * time.Millisecond)
		r.tt.Frame()
		img := r.tt.Image()
		b := img.Bounds()
		copyW := min(r.w, b.Dx())
		copyH := min(r.h, b.Dy())
		for y := 0; y < copyH; y++ {
			srcOff := y * img.Stride
			dstOff := y * r.w * 4
			copy(r.frameBuf[dstOff:dstOff+copyW*4], img.Pix[srcOff:srcOff+copyW*4])
		}
		if r.hasCur {
			drawDesktopPointer(r.frameBuf, r.w, r.h, r.curX, r.curY, r.scale, r.clickT)
		}
		if r.clickT > 0 {
			r.clickT--
		}
		if _, err := r.stdin.Write(r.frameBuf); err != nil {
			r.t.Fatalf("ffmpeg write frame %d: %v", r.frames, err)
		}
		r.frames++
	}
}

func (r *desktopVideoRec) moveTo(tx, ty float32, steps int) {
	if !r.hasCur {
		r.curX, r.curY, r.hasCur = tx, ty, true
		r.tt.Move(tx, ty)
		r.step(2)
		return
	}
	sx, sy := r.curX, r.curY
	for i := 1; i <= steps; i++ {
		p := float32(i) / float32(steps)
		e := 1 - (1-p)*(1-p)*(1-p)
		r.curX = sx + (tx-sx)*e
		r.curY = sy + (ty-sy)*e
		r.tt.Move(r.curX, r.curY)
		r.step(1)
	}
}

func (r *desktopVideoRec) click(tx, ty float32) {
	r.moveTo(tx, ty, 12)
	r.step(4)
	r.clickT = 10
	r.tt.ClickAt(tx, ty)
	r.step(12)
}

func (r *desktopVideoRec) close() {
	_ = r.stdin.Close()
	if err := r.cmd.Wait(); err != nil {
		r.t.Fatalf("ffmpeg exit: %v", err)
	}
}

func TestRecordTimelineAntigravityDemoVideo(t *testing.T) {
	outPath := strings.TrimSpace(os.Getenv("KONG_TIMELINE_VIDEO_PATH"))
	if outPath == "" {
		t.Skip("set KONG_TIMELINE_VIDEO_PATH to record timeline demo video")
	}

	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Developer.MinimalStream = true
	a.material = 1
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Timeline Demo", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	rec := startDesktopTimelineVideo(t, tt.Tester, outPath, 1240, 760, 2)
	defer rec.close()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true

	findBtnContaining := func(substr string) (ui.AccessInfo, bool) {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, substr) {
				return info, true
			}
		}
		return ui.AccessInfo{}, false
	}

	gitStatusOut := strings.Join([]string{
		" M agent_ui.go",
		" M agent_tool_cards.go",
		" M agent_label_motion.go",
		" M agent_client.go",
		"?? agent_timeline_antigravity_test.go",
		" M locales/en.json",
		" M locales/zh-Hans.json",
		" M locales/catalog_gen.go",
		"?? metal_hud_darwin.go",
		"?? metal_hud_other.go",
		"?? mobile_16pro_scroll_video_test.go",
		"?? mobile_ux_video_test.go",
		"?? open_in_apps_desktop.go",
		"?? permission_manifest_test.go",
		"?? server_runtime_desktop_test.go",
		"?? wire_inspector_ui.go",
		"?? workspace_header_ui.go",
	}, "\n")
	gitLogOut := strings.Join([]string{
		"32227f6 (HEAD -> main) fix(orchestrator): inject immediate handoff directive",
		"4243054 fix(ui): show concise Feature description on Orchestrator picker row",
		"4f4439b fix(orchestrator): strip leaked internal prompts",
		"98eb334 feat(agentsvc): generate warm agent-authored handoff",
		"7103bc9 perf(orchestrator): drop duplicate in-thread handoffs",
	}, "\n")

	demoCwd := "/Users/dev/Kong"
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		demoCwd = filepath.Join(home, "Kong")
	}

	// ---- Turn 1: Working -> Thinking -> Running + timer -> Stream -> Worked for -> Expand -> Dual Cards ----
	t0 := tt.Now()
	sv.Status = "running"
	sv.ActiveTurnID = "t1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", SentAtMs: t0.UnixMilli(), Text: "随便说点啥 做点啥"},
	}
	sv.ContentSeq++
	rec.step(36) // 1.2s shimmer "Working"

	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "th1", TurnID: "t1", Kind: "thought", Completed: false, Status: "running",
		SentAtMs: tt.Now().UnixMilli(), ThoughtSummary: "Checking repository status and recent commits",
	})
	sv.ContentSeq++
	rec.step(26) // bare "Thinking"
	rec.step(38) // transitions to "Thinking for 1s" -> "2s"

	sv.Items[1].Completed = true
	sv.Items[1].Status = "completed"
	sv.Items[1].DurationMs = 2100
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{
			ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed",
			SentAtMs: t0.Add(2200 * time.Millisecond).UnixMilli(), DurationMs: 1200,
			Command: "git status --short", Cwd: demoCwd, Output: gitStatusOut,
		},
		&chat.AgentRenderItem{
			ID: "cmd2", TurnID: "t1", Kind: "command", Completed: false, Status: "running",
			SentAtMs: t0.Add(3400 * time.Millisecond).UnixMilli(),
			Command:  "git log --max-count=5 --oneline", Cwd: demoCwd,
		},
	)
	sv.ContentSeq++
	rec.step(24)
	if runBtn, ok := findBtnContaining("Running git log"); ok {
		rec.moveTo(runBtn.Bounds.X+runBtn.Bounds.W*0.5, runBtn.Bounds.Y+runBtn.Bounds.H*0.5, 14)
	}
	rec.step(36) // watch live timer tick while hovered on inline-hug pill

	// Finish cmd2 and stream final answer progressively.
	sv.Items[3].Completed = true
	sv.Items[3].Status = "completed"
	sv.Items[3].DurationMs = 1100
	sv.Items[3].Output = gitLogOut
	sv.ContentSeq++
	rec.step(18) // clean past-tense "Ran 2 commands" + quiet "Working"

	ans1 := &chat.AgentRenderItem{
		ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer",
		Completed: false, Status: "running",
		Text: "",
	}
	sv.Items = append(sv.Items, ans1)
	chunks1 := []string{
		"凌晨一点了。瞄了一眼当前仓库状态：`/Users/dev/Kong` 工作区里攒了 17 个未提交改动，涵盖时间线渲染、双语目录和原生模块。\n\n",
		"想让我顺手干点什么的话，可以选一个：\n\n",
		"1. **整理一下当前改动**：按模块盘点 `git status` / `git diff`，看看哪些能拆成干净的 commit。\n",
		"2. **跑一轮校验**：对改动大的模块跑一次 `go tool mygo vet .` 或定向单测。\n",
		"3. **纯闲聊 / 摸鱼**：聊聊架构想法、吐槽个 bug，或者给你出个主意。",
	}
	for _, ch := range chunks1 {
		ans1.Text += ch
		sv.ContentSeq++
		rec.step(10)
	}
	ans1.Completed = true
	ans1.Status = "completed"
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Disclosures.TurnDurationMs["t1"] = 4400 // intentionally lower than live clock to prove no backwards jump
	sv.Disclosures.TurnCompletedAtMs["t1"] = tt.Now().UnixMilli()
	sv.ContentSeq++
	rec.step(26)

	// Hover & click "Worked for ..." -> flat 2-step disclosure -> open both shell cards & scroll output.
	if workedBtn, ok := findBtnContaining("2 steps"); ok {
		rec.click(workedBtn.Bounds.X+workedBtn.Bounds.W*0.5, workedBtn.Bounds.Y+workedBtn.Bounds.H*0.5)
	}
	rec.step(12)
	if cmd1Btn, ok := findBtnContaining("Ran git status --short"); ok {
		rec.click(cmd1Btn.Bounds.X+cmd1Btn.Bounds.W*0.5, cmd1Btn.Bounds.Y+cmd1Btn.Bounds.H*0.5)
		// Hover card to reveal embedded copy icon & scroll inside shell card.
		cardX := cmd1Btn.Bounds.X + 260
		cardY := cmd1Btn.Bounds.Y + 120
		rec.moveTo(cardX, cardY, 12)
		rec.step(10)
		tt.Wheel(cardX, cardY, 0, 140)
		rec.step(18)
	}
	if cmd2Btn, ok := findBtnContaining("Ran git log --max-count=5 --oneline"); ok {
		rec.click(cmd2Btn.Bounds.X+cmd2Btn.Bounds.W*0.5, cmd2Btn.Bounds.Y+cmd2Btn.Bounds.H*0.5)
		rec.step(16)
	}
	if workedBtn, ok := findBtnContaining("2 steps"); ok {
		rec.click(workedBtn.Bounds.X+workedBtn.Bounds.W*0.5, workedBtn.Bounds.Y+workedBtn.Bounds.H*0.5)
	}
	rec.step(14)

	// ---- Turn 2: Live expand during run -> stays open on completion + left-edge turn minimap jump ----
	t1 := tt.Now()
	sv.Status = "running"
	sv.ActiveTurnID = "t2"
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed",
		SentAtMs: t1.UnixMilli(), Text: "随便调用一些 bash",
	})
	sv.ContentSeq++
	rec.step(24)

	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{
			ID: "cmd3", TurnID: "t2", Kind: "command", Completed: true, Status: "completed",
			SentAtMs: t1.Add(800 * time.Millisecond).UnixMilli(), DurationMs: 900,
			Command: "git ls-files '*.go' | wc -l", Cwd: demoCwd, Output: "     762",
		},
		&chat.AgentRenderItem{
			ID: "cmd4", TurnID: "t2", Kind: "command", Completed: true, Status: "completed",
			SentAtMs: t1.Add(1700 * time.Millisecond).UnixMilli(), DurationMs: 800,
			Command: "ls -lh locales", Cwd: demoCwd,
			Output: "total 3104\n-rw-r--r--  1 dev  staff   1.1M Nov 22 01:35 catalog_gen.go\n-rw-r--r--  1 dev  staff   203K Nov 22 01:25 en.json\n-rw-r--r--  1 dev  staff   176K Nov 22 01:25 zh-Hans.json",
		},
		&chat.AgentRenderItem{
			ID: "cmd5", TurnID: "t2", Kind: "command", Completed: false, Status: "running",
			SentAtMs: t1.Add(2500 * time.Millisecond).UnixMilli(),
			Command:  "git rev-parse --abbrev-ref HEAD", Cwd: demoCwd,
		},
	)
	sv.ContentSeq++
	rec.step(24)

	// User expands live running group mid-flight!
	if runBtn2, ok := findBtnContaining("Running git rev-parse"); ok {
		rec.click(runBtn2.Bounds.X+runBtn2.Bounds.W*0.5, runBtn2.Bounds.Y+runBtn2.Bounds.H*0.5)
	}
	rec.step(14)

	sv.Items[len(sv.Items)-1].Completed = true
	sv.Items[len(sv.Items)-1].Status = "completed"
	sv.Items[len(sv.Items)-1].DurationMs = 700
	sv.Items[len(sv.Items)-1].Output = "main"
	sv.ContentSeq++
	rec.step(18)

	// Expand one card live before answer arrives, then complete turn -> stays open!
	if locBtn, ok := findBtnContaining("Ran ls -lh locales"); ok {
		rec.click(locBtn.Bounds.X+locBtn.Bounds.W*0.5, locBtn.Bounds.Y+locBtn.Bounds.H*0.5)
	}
	ans2 := &chat.AgentRenderItem{
		ID: "a2", TurnID: "t2", Kind: "assistant", Phase: "final_answer",
		Completed: false, Status: "running",
	}
	sv.Items = append(sv.Items, ans2)
	for _, ch := range []string{
		"又测了三条：\n\n",
		"- **当前分支**：`main`\n",
		"- **已跟踪 `.go` 文件数**：`762` 个\n",
		"- **`locales/` 文件**：`en.json` (203K)、`zh-Hans.json` (176K)、`catalog_gen.go` (1.1M)",
	} {
		ans2.Text += ch
		sv.ContentSeq++
		rec.step(9)
	}
	ans2.Completed = true
	ans2.Status = "completed"
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Disclosures.TurnDurationMs["t2"] = 2400
	sv.Disclosures.TurnCompletedAtMs["t2"] = tt.Now().UnixMilli()
	sv.ContentSeq++
	rec.step(30) // stays open cleanly on settle!

	// Click left-edge minimap dot for Turn 1 -> glides up smoothly, then click Turn 2 dot -> glides back.
	if dot1, ok := tt.AccessByRole(ui.RoleButton, "随便说点啥 做点啥"); ok {
		rec.click(dot1.Bounds.X+dot1.Bounds.W*0.5, dot1.Bounds.Y+dot1.Bounds.H*0.5)
		rec.step(20)
	}
	if dot2, ok := tt.AccessByRole(ui.RoleButton, "随便调用一些 bash"); ok {
		rec.click(dot2.Bounds.X+dot2.Bounds.W*0.5, dot2.Bounds.Y+dot2.Bounds.H*0.5)
		rec.step(22)
	}

	// Brief look at default Dark theme (Obsidian Dusk) with the same timeline.
	tt.SetDark(true)
	a.prefs.Interface.Scheme = 2
	rec.step(45)
}
