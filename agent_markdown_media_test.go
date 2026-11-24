package main

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

func TestParseFilePreviewTargetPercentEncodedPaths(t *testing.T) {
	root := t.TempDir()
	spacedDir := filepath.Join(root, "Application Support", "Kong", "scratch")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	videoPath := filepath.Join(spacedDir, "kong-timeline-parity-demo-v2.mp4")
	if err := os.WriteFile(videoPath, []byte("fake-mp4-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	literalPctPath := filepath.Join(spacedDir, "literal%20file.txt")
	if err := os.WriteFile(literalPctPath, []byte("literal"), 0o644); err != nil {
		t.Fatal(err)
	}

	pctVideo := strings.ReplaceAll(videoPath, " ", "%20")
	got, ok := parseFilePreviewTarget(pctVideo, root)
	if !ok || got.Path != videoPath {
		t.Fatalf("parseFilePreviewTarget(%q) = (%+v, %v), want path %q", pctVideo, got, ok, videoPath)
	}

	// Percent-encoded path with :line:col suffix
	pctWithLine := pctVideo + ":42:7"
	got, ok = parseFilePreviewTarget(pctWithLine, root)
	if !ok || got.Path != videoPath || got.Line != 42 || got.Col != 7 {
		t.Fatalf("parseFilePreviewTarget(%q) = (%+v, %v), want line 42 col 7", pctWithLine, got, ok)
	}

	// Percent-encoded path with #L10-L20 fragment
	pctWithFrag := pctVideo + "#L10-L20"
	got, ok = parseFilePreviewTarget(pctWithFrag, root)
	if !ok || got.Path != videoPath || got.Line != 10 || got.EndLine != 20 {
		t.Fatalf("parseFilePreviewTarget(%q) = (%+v, %v), want L10-L20", pctWithFrag, got, ok)
	}

	// Relative percent-encoded path
	got, ok = parseFilePreviewTarget("Application%20Support/Kong/scratch/kong-timeline-parity-demo-v2.mp4", root)
	if !ok || got.Path != videoPath {
		t.Fatalf("relative percent-encoded path = (%+v, %v), want %q", got, ok, videoPath)
	}

	// File whose actual name on disk contains literal "%20" stays literal
	got, ok = parseFilePreviewTarget(literalPctPath, root)
	if !ok || got.Path != literalPctPath {
		t.Fatalf("literal %%20 filename = (%+v, %v), want %q", got, ok, literalPctPath)
	}
}

func TestMarkdownInlineMediaAndPercentEncodedSplitAndBottomFade(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.motion = int(motionOff)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1 // Light theme matching reported screenshot
	a.prefs.Interface.Material = 0
	a.setTestAgentService(h.svc)
	a.agent.daemonLoaded = true
	a.agent.daemon = agentsvc.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "深度研究视频内容", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	scratchDir := filepath.Join(t.TempDir(), "Application Support", "Kong", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	videoPath := filepath.Join(scratchDir, "kong-timeline-parity-demo-v2.mp4")
	if err := os.WriteFile(videoPath, make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(scratchDir, "voice-summary.wav")
	if err := os.WriteFile(audioPath, make([]byte, 1024), 0o644); err != nil {
		t.Fatal(err)
	}
	pctVideoLink := strings.ReplaceAll(videoPath, " ", "%20")

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.SetSize(1280, 820)
	a.bindActivePaneToSession(sess.ID)
	tt.Frame()

	// Seed a multi-paragraph message so scrolling puts text behind the floating composer,
	// plus both an embedded video (angle-bracketed path with spaces), an embedded audio,
	// and a percent-encoded markdown link to the same video.
	filler := strings.Repeat("这是一段较长的验证说明，用来确保聊天内容足够高以便向上滚动并检查底部状态栏区域不会发生正文文字穿透重叠。\n\n", 8)
	assistantBody := fmt.Sprintf(
		"我刚把这 6 处全部按参考视频的质感重写完成，并重录了 **v2 完整演示视频**：\n\n![Kong 时间线对标 v2 完整演示](<%s>)\n\n![语音说明](<%s>)\n\n视频文件：[kong-timeline-parity-demo-v2.mp4](%s)\n\n%s",
		videoPath, audioPath, pctVideoLink, filler,
	)

	a.applyAgentSessionEvent(agentsvc.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: "t-media"})
	a.applyAgentSessionEvent(agentsvc.SessionEvent{Type: "user_message", SessionID: sess.ID, TurnID: "t-media", ItemID: "u-media", Text: "确定已经改了吗 看起来没啥区别啊"})
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:       "item_completed",
		SessionID:  sess.ID,
		TurnID:     "t-media",
		ItemID:     "a-media",
		Status:     "assistant",
		DurationMs: 8000,
		Text:       assistantBody,
	})
	a.applyAgentSessionEvent(agentsvc.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "t-media", Status: "completed"})
	tt.Frame()

	// Scroll up so the embedded media cards sit in the middle and text sits behind the floating composer.
	chatID := a.ensureLayout().activeWindow().FocusedBlockID
	pv := a.agent.ensurePaneView(chatID)
	pv.pinnedBottom = false
	pv.scroll.Y = 40
	tt.Frame()
	tt.Frame()

	// 1. Embedded video must render as an interactive video card (with play button + MP4 badge),
	// NOT as a broken gray image placeholder.
	tx := locales.In("zh-Hans")
	playBtn, ok := tt.AccessByRole(ui.RoleButton, tx.FilePreviewVideoPlay()+": Kong 时间线对标 v2 完整演示")
	if !ok {
		t.Fatalf("expected inline video poster play button, got texts: %v", tt.Texts())
	}
	if playBtn.Bounds.H < 100 {
		t.Fatalf("expected full video card stage height >= 100, got %.1f", playBtn.Bounds.H)
	}
	// Verify the inline video preview card is horizontally centered within the prose column, not flush-left.
	if proseRect, ok := tt.Find("我刚把这 6 处全部按参考视频的质感重写完成，并重录了 v2 完整演示视频："); ok {
		proseMid := proseRect.X + proseRect.W*0.5
		videoMid := playBtn.Bounds.X + playBtn.Bounds.W*0.5
		if diff := proseMid - videoMid; diff < -8 || diff > 8 {
			t.Fatalf("expected inline video preview centered in prose column (proseMid=%.1f, videoMid=%.1f, videoBounds=%+v)", proseMid, videoMid, playBtn.Bounds)
		}
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "MP4") {
		t.Fatalf("expected MP4 format badge in inline video card, got texts: %v", tt.Texts())
	}

	// Embedded audio must render as an interactive audio card with play button.
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentAudioPlay()); !ok {
		t.Fatalf("expected inline audio play button, got texts: %v", tt.Texts())
	}

	// 2. Clicking the percent-encoded link opens the right split preview as a real video (NEVER "未找到文件").
	target, ok := parseFilePreviewTarget(pctVideoLink, proj.RootPath)
	if !ok || target.Path != videoPath {
		t.Fatalf("parseFilePreviewTarget(%q) = (%+v, %v), want %q", pctVideoLink, target, ok, videoPath)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, target)
	tt.Frame()
	tt.Frame()

	var fp *filePreviewPane
	for _, p := range a.filePreviews {
		if p != nil && p.path == videoPath {
			fp = p
			break
		}
	}
	if fp == nil {
		t.Fatalf("expected right split file preview for %q", videoPath)
	}
	if fp.kind != fileKindVideo {
		t.Fatalf("expected fileKindVideo, got %v (videoErr=%q)", fp.kind, fp.videoErr)
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, tx.FilePreviewNotFoundTitle()) {
			t.Fatalf("unexpected File Not Found in preview: %v", tt.Texts())
		}
	}

	// 3. Also verify active inline video player controls render cleanly with a test decoder.
	mockPlayer, err := ui.NewVideoPlayer(&richTestVideoDecoder{})
	if err != nil {
		t.Fatal(err)
	}
	mockPlayer.Pause()
	defer mockPlayer.Close()
	info, err := os.Stat(videoPath)
	if err != nil {
		t.Fatal(err)
	}
	a.agent.inlineVideo = agentInlineVideoState{
		key:     chatID + "|2|0|" + videoPath,
		path:    videoPath,
		modTime: info.ModTime(),
		player:  mockPlayer,
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.FilePreviewVideoPlay()); !ok {
		t.Fatalf("expected active inline video play button, got texts: %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.FilePreviewVideoMute()); !ok {
		t.Fatalf("expected active inline video mute button, got texts: %v", tt.Texts())
	}
	// Clicking the lightbox/fullscreen button on the active inline video opens the modal video preview while reusing the active player.
	fsBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MdVideoPreviewOpen())
	if !ok {
		t.Fatalf("expected inline video lightbox/fullscreen button (%q), got texts: %v", tx.MdVideoPreviewOpen(), tt.Texts())
	}
	tt.ClickAt(fsBtn.Bounds.X+fsBtn.Bounds.W*0.5, fsBtn.Bounds.Y+fsBtn.Bounds.H*0.5)
	tt.Frame()
	if !a.agent.videoPreview.open || a.agent.videoPreview.player != mockPlayer || !a.agent.videoPreview.borrowedInline {
		t.Fatalf("expected video lightbox open borrowing inline player, got %+v", a.agent.videoPreview)
	}
	if a.agent.videoPreview.fullscreen {
		t.Fatal("expected video lightbox to start in modal mode")
	}
	// Toggling full screen inside the video lightbox must only expand the overlay within the window, never altering main window fullscreen state.
	overlayFS, ok := tt.AccessByRole(ui.RoleButton, tx.RemoteDesktopFullScreen())
	if !ok {
		t.Fatalf("expected full screen toggle inside video lightbox, got texts: %v", tt.Texts())
	}
	tt.ClickAt(overlayFS.Bounds.X+overlayFS.Bounds.W*0.5, overlayFS.Bounds.Y+overlayFS.Bounds.H*0.5)
	tt.Frame()
	if !a.agent.videoPreview.fullscreen {
		t.Fatal("expected video lightbox fullscreen state to toggle on")
	}
	exitFS, ok := tt.AccessByRole(ui.RoleButton, tx.RemoteDesktopExitFullScreen())
	if !ok {
		t.Fatalf("expected exit full screen toggle when video lightbox is fullscreen")
	}
	tt.ClickAt(exitFS.Bounds.X+exitFS.Bounds.W*0.5, exitFS.Bounds.Y+exitFS.Bounds.H*0.5)
	tt.Frame()
	if a.agent.videoPreview.fullscreen {
		t.Fatal("expected video lightbox fullscreen state to toggle off")
	}
	a.closeVideoPreview()
	tt.Frame()
	if a.agent.videoPreview.open || a.agent.inlineVideo.player != mockPlayer {
		t.Fatalf("expected closing video lightbox to hand player back to inline video")
	}
	savePNG := func(name string) {
		renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
		if renderDir == "" {
			return
		}
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(renderDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	savePNG("markdown-inline-media-active-light.png")
	a.agent.inlineVideo = agentInlineVideoState{}
	tt.Frame()
	savePNG("markdown-inline-media-idle-light.png")
}
