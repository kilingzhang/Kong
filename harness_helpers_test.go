package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// makeM2TestWAV creates a valid 16kHz PCM16 mono RIFF/WAVE payload with a non-zero 440Hz sine wave.
func makeM2TestWAV(durationMs int) []byte {
	if durationMs <= 0 {
		durationMs = 100
	}
	const (
		sampleRate    = 16000
		channels      = 1
		bitsPerSample = 16
	)
	numSamples := (sampleRate * durationMs) / 1000
	if numSamples < 1 {
		numSamples = 1
	}
	dataSize := numSamples * channels * (bitsPerSample / 8)
	buf := make([]byte, 44+dataSize)

	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], channels)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*channels*(bitsPerSample/8))
	binary.LittleEndian.PutUint16(buf[32:34], channels*(bitsPerSample/8))
	binary.LittleEndian.PutUint16(buf[34:36], bitsPerSample)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))

	for i := 0; i < numSamples; i++ {
		t := float64(i) / float64(sampleRate)
		sample := int16(12000 * math.Sin(2*math.Pi*440*t))
		if sample == 0 {
			sample = 1200
		}
		binary.LittleEndian.PutUint16(buf[44+i*2:44+i*2+2], uint16(sample))
	}
	return buf
}

func writeRender(t *testing.T, dir, name string, tt interface{ Image() *image.RGBA }) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func hasTextFragment(tt *testpreview.Tester, sub string) bool {
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, sub) {
			return true
		}
	}
	return false
}

type richTestVideoDecoder struct {
	frame int
}

func findTiledBlockByKind(wl *workspaceLayout, win *WorkspaceWindow, kind string) *UIBlock {
	for _, layer := range win.Layers {
		if layer.Kind != layerKindTiled {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == kind {
				return blk
			}
		}
	}
	return nil
}

func setupFilePreviewAgentApp(t *testing.T, lang string) (*agentTestHarness, *app, agentproto.Project, agentproto.Session, agentproto.Session, string, string, string, string) {
	t.Helper()
	h := newAgentTestHarness(t, nil)
	repoDir := h.repoDir
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}
	svcGo, readme, imgPath, binPath := setupFilePreviewFixtures(t, repoDir)

	a := newApp()
	a.prefs.Interface.Language = lang
	a.prefs.Interface.Scheme = 1
	a.material = 0
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
		Models: []agentproto.ModelOption{
			{
				ID:                     "gpt-6.1-sol",
				Model:                  "gpt-6.1-sol",
				DisplayName:            "GPT-6.1-Sol",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	}

	proj, _, err := h.svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := h.svc.CreateSession(proj.ID, "理解下当前项目", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := h.svc.CreateSession(proj.ID, "跟进改动", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	return h, a, proj, s1, s2, svcGo, readme, imgPath, binPath
}

func setupFilePreviewFixtures(t *testing.T, repoDir string) (serviceGoPath, readmePath, imagePath, binPath string) {
	t.Helper()

	serviceGoPath = filepath.Join(repoDir, "internal", "codexsvc", "service.go")
	if err := os.MkdirAll(filepath.Dir(serviceGoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var src strings.Builder
	src.WriteString("package codexsvc\n\n")
	for ln := 3; ln <= 1200; ln++ {
		switch ln {
		case 349:
			src.WriteString("func HydrateSession(id string) string { // MARK_LINE_349")
		case 660:
			src.WriteString("\tconst approvalPolicy = \"on-request\" // MARK_LINE_660")
		case 1090:
			src.WriteString("\treturn formatHistoryTurn(turnID) // MARK_LINE_1090")
		default:
			fmt.Fprintf(&src, "var generatedLine%04d = %d", ln, ln)
		}
		if ln < 1200 {
			src.WriteByte('\n')
		}
	}
	if err := os.WriteFile(serviceGoPath, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	readmePath = filepath.Join(repoDir, "README.md")
	var md strings.Builder
	md.WriteString("# Kong Workspace\n\nRendered overview paragraph.\n\n")
	for i := 5; i <= 60; i++ {
		if i == 45 {
			md.WriteString("## Line 45 Section Anchor\n")
		} else {
			fmt.Fprintf(&md, "- Documentation item %02d in README\n", i)
		}
	}
	if err := os.WriteFile(readmePath, []byte(md.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	imagePath = filepath.Join(repoDir, "logo.png")
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 72, G: 132, B: 238, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imagePath, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	binPath = filepath.Join(repoDir, "payload.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 0x50, 0x4e, 0x00, 0x01, 0x02, 0x03}, 0o644); err != nil {
		t.Fatal(err)
	}
	return serviceGoPath, readmePath, imagePath, binPath
}

func saveSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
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

func seed16ProLongContentApp(t *testing.T) (*app, agentproto.Project, agentproto.Session, *UIBlock, *chat.SessionView) {
	t.Helper()
	a, svc, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Motion = int(kit.MotionSnappy)

	for i := 1; i <= 28; i++ {
		title := fmt.Sprintf("Session #%02d — Long List & Scroll Audit", i)
		if _, snap, err := svc.CreateSession(proj.ID, title, "", ""); err == nil {
			a.chatCtrl().ApplyAgentIndex(snap)
		}
	}
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)

	for i := 1; i <= 45; i++ {
		fname := fmt.Sprintf("module_%02d_scroll_controller.go", i)
		var b strings.Builder
		fmt.Fprintf(&b, "package scrollmod\n\n// File %02d with wide lines and 140 lines of code for iPhone 16 Pro scroll testing.\n\n", i)
		for line := 1; line <= 140; line++ {
			fmt.Fprintf(&b, "func HandleScrollFrame_%02d_%03d(viewportWidth, viewportHeight, scrollOffsetY, maxScrollY float32) float32 { return scrollOffsetY + %d.0 }\n", i, line, line)
		}
		if err := os.WriteFile(filepath.Join(proj.RootPath, fname), []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now()
	var items []*chat.AgentRenderItem
	for i := 0; i < 16; i++ {
		tid := fmt.Sprintf("long-t%d", i)
		uText := fmt.Sprintf("Turn %02d: Inspect portrait 393×852 scroll physics, diagonal thumb drag tolerance, wide code horizontal pan, and bottom safe-area inset behavior.", i+1)
		aText := fmt.Sprintf("Completed pass %02d on iPhone 16 Pro (`393×852`, `SafeTop=59`, `SafeBottom=34`).\n\n", i+1)
		if i%3 == 0 {
			aText += "```go\nfunc auditPortraitScrollAndHorizontalPanInteraction(viewportW, viewportH, safeTop, safeBottom, touchStartX, touchDeltaX, touchDeltaY float32) bool {\n    return touchStartX <= 36 && touchDeltaX > 1.5*touchDeltaY && viewportW < 600\n}\n```\n"
		} else if i%3 == 1 {
			aText += "| Surface | Height | SafeBottom | Horizontal Scroll | Edge Gesture | Status |\n| --- | --- | --- | --- | --- | --- |\n| Chat Timeline | 2400pt | 34pt | Code + Tables | Left-edge Drawer | Checking |\n| Sidebar Drawer | 1900pt | 34pt | None | Swipe Left Close | Checking |\n| File Preview | 3200pt | 34pt | Wide Code Pan | Left-edge Pop | Checking |\n"
		} else {
			aText += "- Verified vertical scroll momentum and deceleration curve.\n- Checked nested disclosure cards and touch targets.\n- Confirmed bottom padding keeps final lines clear of the Home Indicator."
		}
		items = append(items,
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("long-u%d", i), TurnID: tid, Kind: "user",
				Completed: true, Status: "completed",
				SentAtMs: now.Add(-time.Duration(35-i*2) * time.Minute).UnixMilli(),
				Text:     uText,
			},
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("long-a%d", i), TurnID: tid, Kind: "assistant",
				Phase: "final_answer", Completed: true, Status: "completed",
				Text: aText,
			},
		)
	}
	sv.Items = items
	sv.LatestTurnID = "long-t15"
	sv.ContentSeq++
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = true
	return a, proj, sess, blk, sv
}

func advanceAndFrame(tt *ui.Tester, step time.Duration, frames int) {
	for range frames {
		tt.Advance(step)
		tt.Frame()
	}
}

func seedLongStreamingMobileApp(t *testing.T, lang string) (*app, agentproto.Project, agentproto.Session, *UIBlock, *chat.SessionView, *chat.AgentRenderItem) {
	t.Helper()
	a, _, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = lang
	a.prefs.Interface.Scheme = 2
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Motion = int(kit.MotionSnappy)

	now := time.Now()
	var items []*chat.AgentRenderItem
	for i := 0; i < 8; i++ {
		tid := fmt.Sprintf("hist-t%d", i)
		uText := fmt.Sprintf("Turn %d: Please audit the streaming buffer and scroll anchor behavior in module %d, especially when the viewport resizes under mobile keyboard transitions.", i+1, i+1)
		aText := fmt.Sprintf("Checked module %d.\n\n- Verified `TrackScroll` preserves user offset when `Scrolling()` is active.\n- Confirmed `MaxY` clamping happens after layout settles so rapid token appends do not flicker.\n- Noted composer growth interacts with bottom padding when the keyboard is docked.", i+1)
		if lang == "zh-Hans" {
			uText = fmt.Sprintf("第 %d 轮：请检查模块 %d 的流式缓冲与滚动锚点逻辑，特别是移动端键盘弹起和输入框换行时视图高度变化的处理。", i+1, i+1)
			aText = fmt.Sprintf("已完成模块 %d 检查：\n\n- 确认 `TrackScroll` 在用户手势滑动期间不会强制改写滚动位置。\n- 确认长对话底部跟随与内容增量更新保持同步，无闪烁。\n- 记录了键盘展开时输入区与排队卡片占用的垂直高度。", i+1)
		}
		items = append(items,
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("hist-u%d", i), TurnID: tid, Kind: "user",
				Completed: true, Status: "completed",
				SentAtMs: now.Add(-time.Duration(20-i*2) * time.Minute).UnixMilli(),
				Text:     uText,
			},
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("hist-a%d", i), TurnID: tid, Kind: "assistant",
				Phase: "final_answer", Completed: true, Status: "completed",
				Text: aText,
			},
		)
	}

	activeUser := "Now design the complete streaming scroll + multiline composer architecture and list every edge case to guard."
	activeThought := "Tracing TrackScroll viewport shrink, composer line-growth, and queued turn layout"
	activeInitial := "Analyzing the streaming conversation input flow across compact viewports:\n\n"
	if lang == "zh-Hans" {
		activeUser = "现在请详细梳理移动端流式输出时的长对话输入体验方案，并逐条列出需要重点处理的边界场景。"
		activeThought = "正在分析长对话流式渲染、键盘弹起高度分配、队列卡片与滚动锚点"
		activeInitial = "正在为你梳理移动端流式输出场景下的长对话输入体验优化方案：\n\n"
	}

	streamAns := &chat.AgentRenderItem{
		ID:        "live-a",
		TurnID:    "live-turn",
		Kind:      "assistant",
		Phase:     "final_answer",
		Completed: false,
		Status:    "in_progress",
		Text:      activeInitial,
	}
	items = append(items,
		&chat.AgentRenderItem{
			ID: "live-u", TurnID: "live-turn", Kind: "user",
			Completed: true, Status: "completed",
			SentAtMs: now.Add(-12 * time.Second).UnixMilli(),
			Text:     activeUser,
		},
		&chat.AgentRenderItem{
			ID: "live-th", TurnID: "live-turn", Kind: "thought",
			Completed: true, Status: "completed",
			ThoughtSummary: activeThought,
			ThoughtText:    "Checking composer height budget above IME, queued turns compact mode, and focus stability.",
		},
		streamAns,
	)

	sv.Items = items
	sv.ActiveTurnID = "live-turn"
	sv.LatestTurnID = "live-turn"
	sv.Status = "running"
	sv.ContentSeq++

	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].Status = "running"
		}
	}
	a.chatCtrl().ApplyAgentIndex(a.chatCtrl().State.Index)
	sess.Status = "running"

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = true
	pv.Draft = ""
	return a, proj, sess, blk, sv, streamAns
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

// peerTestKongdNodes makes two linked test servers (see
// startIsolatedTestKongdWithShell) one another's devices: each is saved in
// the other's registry, reached on its device key, and the local one joins
// the remote one with its code's link. It waits until localCli's
// mesh.nodes.list reports peerID online.
func peerTestKongdNodes(t *testing.T, localCli, remoteCli *kongrpc.Client, peerID, label string) (kongproto.HostRecord, kongproto.ServerStatus) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	localSt, remoteSt := linkedTestStatus(t, ctx, localCli), linkedTestStatus(t, ctx, remoteCli)
	save := func(on *kongrpc.Client, id, label string, st kongproto.ServerStatus) kongproto.HostRecord {
		card := *st.NodeCard
		out, err := on.PutHost(ctx, kongproto.HostRecord{
			ID:        id,
			HostID:    st.HostID,
			Label:     label,
			Endpoints: []string{kongproto.FormatIrohP2PEndpoint(card.DeviceKey())},
			Card:      &card,
		})
		if err != nil {
			t.Fatalf("PutHost(%s): %v", id, err)
		}
		return out.Host
	}
	host := save(localCli, peerID, label, remoteSt)
	save(remoteCli, "host:test-local", "Test Local", localSt)
	code, err := remoteCli.DevicesLink(ctx)
	if err != nil {
		t.Fatalf("devices link on %s: %v", label, err)
	}
	if _, err := localCli.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: code.Link}); err != nil {
		t.Fatalf("join %s: %v", label, err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var list kongrpc.MeshNodesListOutput
		if err := localCli.Call(ctx, "mesh.nodes.list", struct{}{}, &list); err == nil {
			for _, n := range list.Nodes {
				if n.ID == host.ID && n.Online {
					return host, remoteSt
				}
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for peer %q to come online in PeerHub", host.ID)
	return kongproto.HostRecord{}, kongproto.ServerStatus{}
}

// linkedTestStatus waits for a linked test server's device link and returns
// its status, skipping the test on a machine with no local address to link
// on.
func linkedTestStatus(t *testing.T, ctx context.Context, cli *kongrpc.Client) kongproto.ServerStatus {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		st, err := cli.GetStatus(ctx)
		if err == nil && st.NodeCard != nil && st.NodeCard.DeviceKey() != "" && len(st.NodeCard.Channels.P2P.DirectAddrs) > 0 {
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Skip("no device link with a local address on this machine")
	return kongproto.ServerStatus{}
}

// startIsolatedTestKongdWithShell starts an isolated kongd instance suitable for
// PTY terminal and PeerHub mesh tests (scrubbing daily-instance env vars and
// Claude Code without stripping /bin:/usr/bin needed by /bin/sh and /bin/zsh).
// Its device link runs on local addresses only (no relay, no discovery), so
// two of them can be paired with peerTestKongdNodes.
func startIsolatedTestKongdWithShell(t *testing.T, onEvent func(kongrpc.SequencedEvent)) (*kongd.Server, *kongrpc.Client, kongrpc.BootstrapOutput, string) {
	t.Helper()
	t.Setenv("KONG_STATE_DIR", "")
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("CLAUDE_BINARY_PATH", "")
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")

	stateDir, err := os.MkdirTemp("/tmp", "kngterm-*")
	if err != nil {
		t.Fatal(err)
	}
	cfg := daemonctl.Config{
		StateDir:                stateDir,
		DisableMCPHTTP:          true,
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
	}
	srv, err := kongd.NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		_ = os.RemoveAll(stateDir)
		t.Fatalf("kongd.NewServer: %v", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- srv.Run(runCtx)
	}()

	var (
		cli  *kongrpc.Client
		boot kongrpc.BootstrapOutput
	)
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		c, b, cErr := kongrpc.Connect(runCtx, kongrpc.ClientOptions{
			Config:      daemonctl.Config{StateDir: stateDir},
			ClientLabel: "test-terminal",
			Bootstrap:   func() kongrpc.BootstrapInput { return kongrpc.BootstrapInput{WantDataTickets: true} },
			AutoStart:   false,
			OnEvent:     onEvent,
		})
		if cErr == nil {
			cli = c
			boot = b
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		srv.Shutdown()
		cancel()
		<-doneCh
		_ = os.RemoveAll(stateDir)
		t.Fatal("failed to connect to isolated terminal kongd")
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		cli.Close(closeCtx)
		closeCancel()
		srv.Shutdown()
		cancel()
		select {
		case <-doneCh:
		case <-time.After(4 * time.Second):
		}
		_ = os.RemoveAll(stateDir)
	})
	return srv, cli, boot, stateDir
}

func runWorkspaceTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func saveWorkspaceSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		return
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f, err := os.Create(filepath.Join(renderDir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func setupWorkspaceTestGitRepo(t *testing.T) (repoDir, bareDir string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	root := t.TempDir()
	bareDir = filepath.Join(root, "origin.git")
	repoDir = filepath.Join(root, "Kong")
	runWorkspaceTestGit(t, root, "init", "--bare", bareDir)
	runWorkspaceTestGit(t, root, "init", "-b", "main", repoDir)
	runWorkspaceTestGit(t, repoDir, "config", "user.name", "Test User")
	runWorkspaceTestGit(t, repoDir, "config", "user.email", "test@example.com")

	var bigLines strings.Builder
	for i := 1; i <= 140; i++ {
		fmt.Fprintf(&bigLines, "line %03d initial content\n", i)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte(bigLines.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "package.json"), []byte(`{"scripts":{"dev":"echo dev"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runWorkspaceTestGit(t, repoDir, "add", "main.go", "package.json")
	runWorkspaceTestGit(t, repoDir, "commit", "-m", "initial")
	runWorkspaceTestGit(t, repoDir, "remote", "add", "origin", bareDir)
	runWorkspaceTestGit(t, repoDir, "push", "-u", "origin", "main")

	// Dirty tracked file + untracked file for Changes stats & scrollable diff.
	var edited strings.Builder
	for i := 1; i <= 140; i++ {
		if i%3 == 0 {
			fmt.Fprintf(&edited, "line %03d updated content for scroll testing\n", i)
		} else {
			fmt.Fprintf(&edited, "line %03d initial content\n", i)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte(edited.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "extra.txt"), []byte("new line 1\nnew line 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return repoDir, bareDir
}

func (d *richTestVideoDecoder) frames() []image.Image {
	mk := func(r, g, b uint8) image.Image {
		img := image.NewRGBA(image.Rect(0, 0, 480, 270))
		for y := 0; y < 270; y++ {
			for x := 0; x < 480; x++ {
				shade := uint8(30 + (x*90)/480)
				img.SetRGBA(x, y, color.RGBA{R: r + shade/3, G: g + shade/3, B: b + shade/2, A: 255})
			}
		}
		return img
	}
	return []image.Image{mk(28, 30, 40), mk(52, 40, 48), mk(28, 46, 54)}
}

func (d *richTestVideoDecoder) Next() (ui.VideoFrame, error) {
	frames := d.frames()
	if d.frame >= len(frames) {
		return ui.VideoFrame{}, io.EOF
	}
	f := ui.VideoFrame{Image: frames[d.frame], Duration: 4 * time.Second}
	d.frame++
	return f, nil
}

func (d *richTestVideoDecoder) Rewind() error {
	d.frame = 0
	return nil
}

func (d *richTestVideoDecoder) Duration() time.Duration { return 12 * time.Second }

func (a *app) orchestratorGlobalSlotModels(tx locales.Messages) (plannerName, executorName string) {
	plannerName = tx.SchedProfilesSlotPlanner()
	executorName = tx.SchedProfilesSlotExecutor()
	for _, prof := range a.settings.ExecutionProfilesList() {
		switch strings.ToLower(strings.TrimSpace(prof.ID)) {
		case agentproto.ProfileSlotPlanner:
			plannerName = a.settings.ProfileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
		case agentproto.ProfileSlotExecutor:
			executorName = a.settings.ProfileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
		}
	}
	return plannerName, executorName
}

func (a *app) selectTheme(t prefs.AppTheme) {
	settingsui.SelectTheme(&a.prefs.Themes, t)
	a.preferencesChanged()
}

func (a *app) agentStartTurn(sessionID, blockID, prompt, model, effort string) {
	a.agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, "", "", nil)
}

func (a *app) bindCreatedAgentSessionAndStartTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, sess agentproto.Session, snap agentproto.IndexSnapshot) {
	a.bindCreatedAgentSessionAndSubmitTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, nil, nil, nil, sess, snap)
}

func (a *app) agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string) {
	var media []agentproto.MediaInput
	var skills []agentproto.SkillInput
	var mentions []agentproto.MentionInput
	if pv := a.chatCtrl().State.Panes[blockID]; pv != nil {
		media = agentchat.CloneMedia(pv.Media)
		skills = agentchat.CloneSkills(pv.SelectedSkills)
		mentions = agentchat.PruneMentions(prompt, pv.Mentions)
	}
	a.agentSubmitTurn(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions)
}

func (a *app) bindCreatedAgentSessionAndSubmitTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput, sess agentproto.Session, snap agentproto.IndexSnapshot) {
	a.bindCreatedAgentSessionAndSubmitTurnWithAttach(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, media, skills, mentions, sess, snap, false, 0, nil)
}

func (a *app) bindCreatedAgentSessionAndSubmitTurnWithAttach(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput, sess agentproto.Session, snap agentproto.IndexSnapshot, alreadyAttached bool, lastSeq uint64, prebuiltOpt *chat.AgentRenderItem) {
	a.chatCtrl().BindCreatedAgentSession(chat.AgentTurnSubmitRequest{
		ProjectID: projectID, BlockID: blockID, Prompt: prompt,
		Model: model, Effort: effort, SandboxMode: sandboxMode, ServiceTier: serviceTier,
		Attachments: atts, Media: media, Skills: skills, Mentions: mentions,
	}, chat.AgentCreatedSessionBind{
		Session: sess, Index: &snap, AlreadyAttached: alreadyAttached, LastSeq: lastSeq, PrebuiltOpt: prebuiltOpt,
	})
}

func extractTurnInputText(raw json.RawMessage) string {
	var parsed struct {
		Input []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
	}
	_ = json.Unmarshal(raw, &parsed)
	var parts []string
	for _, item := range parsed.Input {
		if item.Type == "text" && strings.TrimSpace(item.Text) != "" {
			parts = append(parts, strings.TrimSpace(item.Text))
		}
	}
	return strings.Join(parts, "\n")
}

func saveTranslationPreviewPNG(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tt.Frame()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func saveMobileRenderPNG(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// rightPanelTab returns the block behind the first Right Panel tab of kind in
// the active window.
func rightPanelTab(a *app, kind string) *UIBlock {
	wl := a.wsCtrl().EnsureLayout()
	rpBlk := findTiledBlockByKind(wl, wl.ActiveWindow(), blockKindRightPanel)
	if rpBlk == nil {
		return nil
	}
	for _, s := range a.wsCtrl().EnsureRightPanelPane(rpBlk.ID).Surfaces {
		if s.Kind == kind {
			return wl.Blocks[s.SubBlockID]
		}
	}
	return nil
}
