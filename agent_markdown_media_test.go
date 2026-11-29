package main

import (
	chat "kong/internal/ui/chat"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"kong/internal/agentproto"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/explorer"
	"kong/internal/ui/kit"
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
	got, ok := kit.ParseFilePreviewTarget(pctVideo, root)
	if !ok || got.Path != videoPath {
		t.Fatalf("parseFilePreviewTarget(%q) = (%+v, %v), want path %q", pctVideo, got, ok, videoPath)
	}

	// Percent-encoded path with :line:col suffix
	pctWithLine := pctVideo + ":42:7"
	got, ok = kit.ParseFilePreviewTarget(pctWithLine, root)
	if !ok || got.Path != videoPath || got.Line != 42 || got.Col != 7 {
		t.Fatalf("parseFilePreviewTarget(%q) = (%+v, %v), want line 42 col 7", pctWithLine, got, ok)
	}

	// Percent-encoded path with #L10-L20 fragment
	pctWithFrag := pctVideo + "#L10-L20"
	got, ok = kit.ParseFilePreviewTarget(pctWithFrag, root)
	if !ok || got.Path != videoPath || got.Line != 10 || got.EndLine != 20 {
		t.Fatalf("parseFilePreviewTarget(%q) = (%+v, %v), want L10-L20", pctWithFrag, got, ok)
	}

	// Relative percent-encoded path
	got, ok = kit.ParseFilePreviewTarget("Application%20Support/Kong/scratch/kong-timeline-parity-demo-v2.mp4", root)
	if !ok || got.Path != videoPath {
		t.Fatalf("relative percent-encoded path = (%+v, %v), want %q", got, ok, videoPath)
	}

	// File whose actual name on disk contains literal "%20" stays literal
	got, ok = kit.ParseFilePreviewTarget(literalPctPath, root)
	if !ok || got.Path != literalPctPath {
		t.Fatalf("literal %%20 filename = (%+v, %v), want %q", got, ok, literalPctPath)
	}
}

func TestVideoPreviewScrubberPaintsDuringExit(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionSnappy)
	player, err := ui.NewVideoPlayer(&richTestVideoDecoder{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(player.Close)
	player.Pause()
	a.media().VideoPreview = mediaui.VideoPreviewState{Open: true, Title: "Video", Player: player}

	tt := ui.NewTester(func(c *ui.Context) {
		a.media().RenderVideoPreviewOverlay(c, nil, kit.Palette{})
	}, 960, 640)
	tt.Advance(300 * time.Millisecond)
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().FilePreviewVideoSeek()); !ok {
		t.Fatal("video preview scrubber did not render")
	}

	a.media().CloseVideoPreview()
	tt.Frame()
	tt.Advance(50 * time.Millisecond)
	tt.Advance(150 * time.Millisecond)
}

func TestMarkdownInlineMediaAndPercentEncodedSplitAndBottomFade(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1 // Light theme matching reported screenshot
	a.prefs.Interface.Material = 0
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "深度研究视频内容", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	// Seed a multi-paragraph message so scrolling puts text behind the floating composer,
	// plus both an embedded video (angle-bracketed path with spaces), an embedded audio,
	// and a percent-encoded markdown link to the same video.
	filler := strings.Repeat("这是一段较长的验证说明，用来确保聊天内容足够高以便向上滚动并检查底部状态栏区域不会发生正文文字穿透重叠。\n\n", 8)
	assistantBody := fmt.Sprintf(
		"我刚把这 6 处全部按参考视频的质感重写完成，并重录了 **v2 完整演示视频**：\n\n![Kong 时间线对标 v2 完整演示](<%s>)\n\n![语音说明](<%s>)\n\n视频文件：[kong-timeline-parity-demo-v2.mp4](%s)\n\n%s",
		videoPath, audioPath, pctVideoLink, filler,
	)

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: "t-media"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "user_message", SessionID: sess.ID, TurnID: "t-media", ItemID: "u-media", Text: "确定已经改了吗 看起来没啥区别啊"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "item_completed",
		SessionID:  sess.ID,
		TurnID:     "t-media",
		ItemID:     "a-media",
		Status:     "assistant",
		DurationMs: 8000,
		Text:       assistantBody,
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "t-media", Status: "completed"})
	tt.Frame()

	// Scroll up so the embedded media cards sit in the middle and text sits behind the floating composer.
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(chatID)
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 40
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
	target, ok := kit.ParseFilePreviewTarget(pctVideoLink, proj.RootPath)
	if !ok || target.Path != videoPath {
		t.Fatalf("parseFilePreviewTarget(%q) = (%+v, %v), want %q", pctVideoLink, target, ok, videoPath)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, target)
	tt.Frame()
	tt.Frame()

	var fpSnap *explorer.PreviewSnapshot
	for _, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			if s, ok := a.explorer().PreviewSnapshot(blk.ID); ok && s.Path == videoPath {
				sCopy := s
				fpSnap = &sCopy
				break
			}
		}
	}
	if fpSnap == nil {
		t.Fatalf("expected right split file preview for %q", videoPath)
	}
	if fpSnap.KindName != "video" {
		t.Fatalf("expected video preview kind, got %q (err=%q)", fpSnap.KindName, fpSnap.ErrText)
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
	a.markdown().InlineVideo = markdownui.InlineVideoState{
		Key:     chatID + "|2|0|" + videoPath,
		Path:    videoPath,
		ModTime: info.ModTime(),
		Player:  mockPlayer,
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
	if !a.media().VideoPreview.Open || a.media().VideoPreview.Player != mockPlayer || !a.media().VideoPreview.BorrowedInline {
		t.Fatalf("expected video lightbox open borrowing inline player, got %+v", a.media().VideoPreview)
	}
	if a.media().VideoPreview.Fullscreen {
		t.Fatal("expected video lightbox to start in modal mode")
	}
	// Toggling full screen inside the video lightbox must only expand the overlay within the window, never altering main window fullscreen state.
	overlayFS, ok := tt.AccessByRole(ui.RoleButton, tx.RemoteDesktopFullScreen())
	if !ok {
		t.Fatalf("expected full screen toggle inside video lightbox, got texts: %v", tt.Texts())
	}
	tt.ClickAt(overlayFS.Bounds.X+overlayFS.Bounds.W*0.5, overlayFS.Bounds.Y+overlayFS.Bounds.H*0.5)
	tt.Frame()
	if !a.media().VideoPreview.Fullscreen {
		t.Fatal("expected video lightbox fullscreen state to toggle on")
	}
	exitFS, ok := tt.AccessByRole(ui.RoleButton, tx.RemoteDesktopExitFullScreen())
	if !ok {
		t.Fatalf("expected exit full screen toggle when video lightbox is fullscreen")
	}
	tt.ClickAt(exitFS.Bounds.X+exitFS.Bounds.W*0.5, exitFS.Bounds.Y+exitFS.Bounds.H*0.5)
	tt.Frame()
	if a.media().VideoPreview.Fullscreen {
		t.Fatal("expected video lightbox fullscreen state to toggle off")
	}
	a.media().CloseVideoPreview()
	tt.Frame()
	if a.media().VideoPreview.Open || a.markdown().InlineVideo.Player != mockPlayer {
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
	a.markdown().InlineVideo = markdownui.InlineVideoState{}
	tt.Frame()
	savePNG("markdown-inline-media-idle-light.png")
}

type sizedTestVideoDecoder struct {
	w, h int
	idx  int
}

func (d *sizedTestVideoDecoder) Next() (ui.VideoFrame, error) {
	if d.idx >= 2 {
		return ui.VideoFrame{}, io.EOF
	}
	img := image.NewRGBA(image.Rect(0, 0, d.w, d.h))
	fill := color.RGBA{R: 42, G: 112, B: 224, A: 255}
	for y := 0; y < d.h; y++ {
		for x := 0; x < d.w; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	d.idx++
	return ui.VideoFrame{Image: img, Duration: 2 * time.Second}, nil
}

func (d *sizedTestVideoDecoder) Rewind() error           { d.idx = 0; return nil }
func (d *sizedTestVideoDecoder) Duration() time.Duration { return 4 * time.Second }

func TestFitMediaBoxSizeAndVideoCardSizing(t *testing.T) {
	// Tall iPhone portrait screenshot (786x1704) must scale down by height while keeping portrait aspect ratio.
	pw, ph := kit.FitMediaBoxSize(786, 1704, markdownui.InlineMarkdownImageMaxWidth, markdownui.InlineMarkdownImageMaxHeight)
	if pw <= 0 || pw > markdownui.InlineMarkdownImageMaxWidth || ph != markdownui.InlineMarkdownImageMaxHeight {
		t.Fatalf("portrait fit = %.0fx%.0f, want width<=%.0f height==%.0f", pw, ph, markdownui.InlineMarkdownImageMaxWidth, markdownui.InlineMarkdownImageMaxHeight)
	}
	if math.Abs(float64(pw/ph)-786.0/1704.0) > 0.02 {
		t.Fatalf("portrait aspect ratio distorted: got %.3f want %.3f", pw/ph, 786.0/1704.0)
	}

	// Wide Retina desktop screenshot (2560x1440) must scale down by width (480x270).
	lw, lh := kit.FitMediaBoxSize(2560, 1440, markdownui.InlineMarkdownImageMaxWidth, markdownui.InlineMarkdownImageMaxHeight)
	if lw != 480 || lh != 270 {
		t.Fatalf("landscape fit = %.0fx%.0f, want 480x270", lw, lh)
	}

	// Small image (120x48) must never upscale.
	sw, sh := kit.FitMediaBoxSize(120, 48, markdownui.InlineMarkdownImageMaxWidth, markdownui.InlineMarkdownImageMaxHeight)
	if sw != 120 || sh != 48 {
		t.Fatalf("small image fit = %.0fx%.0f, want 120x48", sw, sh)
	}

	// Portrait video shrinks card width to minimum active controls width instead of 480pt wide pillarboxes.
	vcw, vsh := markdownui.SizeInlineVideoCard(786, 1704, markdownui.InlineMarkdownVideoMaxWidth, markdownui.InlineMarkdownVideoMaxStageHeight)
	if vcw != markdownui.InlineMarkdownVideoMinActiveWidth || vsh != markdownui.InlineMarkdownVideoMaxStageHeight {
		t.Fatalf("portrait video card = %.0fx%.0f, want %.0fx%.0f", vcw, vsh, markdownui.InlineMarkdownVideoMinActiveWidth, markdownui.InlineMarkdownVideoMaxStageHeight)
	}

	// Landscape 16:9 video fills max width with proportional height.
	lcw, lsh := markdownui.SizeInlineVideoCard(1920, 1080, markdownui.InlineMarkdownVideoMaxWidth, markdownui.InlineMarkdownVideoMaxStageHeight)
	if lcw != 480 || lsh != 270 {
		t.Fatalf("landscape video card = %.0fx%.0f, want 480x270", lcw, lsh)
	}

	// Compact mobile viewport caps both width and stage height.
	mcw, msh := markdownui.SizeInlineVideoCard(1920, 1080, markdownui.InlineMarkdownVideoCompactMaxWidth, markdownui.InlineMarkdownVideoCompactMaxHeight)
	if mcw != 320 || msh != 180 {
		t.Fatalf("compact landscape video card = %.0fx%.0f, want 320x180", mcw, msh)
	}
}

func TestMarkdownInlineImageAndVideoMaxBounds(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 0
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "图片视频预览尺寸限制", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	mediaDir := filepath.Join(t.TempDir(), "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	portraitImg := filepath.Join(mediaDir, "iphone-shot.png")
	landscapeImg := filepath.Join(mediaDir, "desktop-shot.png")
	portraitVid := filepath.Join(mediaDir, "mobile-demo.mp4")
	if err := os.WriteFile(portraitImg, encodeSolidTestPNG(t, 786, 1704, color.RGBA{R: 235, G: 238, B: 246, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(landscapeImg, encodeSolidTestPNG(t, 2560, 1440, color.RGBA{R: 48, G: 96, B: 184, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(portraitVid, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.SetSize(1280, 840)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true

	const portraitAlt = "iPhone 竖屏截图"
	const landscapeAlt = "桌面宽屏截图"
	const videoAlt = "移动端竖屏录屏"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-bounds", TurnID: "t-bounds", Kind: "user", Completed: true, Status: "completed", Text: "检查一下图片和视频预览"},
		{
			ID:        "a-bounds",
			TurnID:    "t-bounds",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text: "实测与效果预览：\n\n" +
				"![" + portraitAlt + "](<" + portraitImg + ">)\n\n" +
				"![" + landscapeAlt + "](<" + landscapeImg + ">)\n\n" +
				"![" + videoAlt + "](<" + portraitVid + ">)\n\n" +
				"以上预览均保持紧凑比例，点击可查看大图与全屏视频。",
		},
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(chatID)
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 0
	tt.Frame()

	pInfo, ok := tt.AccessByRole(ui.RoleImage, portraitAlt)
	if !ok {
		t.Fatalf("missing portrait markdown image %q", portraitAlt)
	}
	if pInfo.Bounds.H > markdownui.InlineMarkdownImageMaxHeight+2 || pInfo.Bounds.W > markdownui.InlineMarkdownImageMaxWidth+2 {
		t.Fatalf("portrait image exceeded max bounds: got %.1fx%.1f, max %.0fx%.0f",
			pInfo.Bounds.W, pInfo.Bounds.H, markdownui.InlineMarkdownImageMaxWidth, markdownui.InlineMarkdownImageMaxHeight)
	}
	if pInfo.Bounds.W >= pInfo.Bounds.H || math.Abs(float64(pInfo.Bounds.W/pInfo.Bounds.H)-786.0/1704.0) > 0.04 {
		t.Fatalf("portrait image lost aspect ratio: got %.1fx%.1f (ratio %.3f, want %.3f)",
			pInfo.Bounds.W, pInfo.Bounds.H, pInfo.Bounds.W/pInfo.Bounds.H, 786.0/1704.0)
	}

	lInfo, ok := tt.AccessByRole(ui.RoleImage, landscapeAlt)
	if !ok {
		t.Fatalf("missing landscape markdown image %q", landscapeAlt)
	}
	if lInfo.Bounds.W > markdownui.InlineMarkdownImageMaxWidth+2 || lInfo.Bounds.H > markdownui.InlineMarkdownImageMaxHeight+2 {
		t.Fatalf("landscape image exceeded max bounds: got %.1fx%.1f, max %.0fx%.0f",
			lInfo.Bounds.W, lInfo.Bounds.H, markdownui.InlineMarkdownImageMaxWidth, markdownui.InlineMarkdownImageMaxHeight)
	}
	if lInfo.Bounds.W <= lInfo.Bounds.H || math.Abs(float64(lInfo.Bounds.W/lInfo.Bounds.H)-2560.0/1440.0) > 0.04 {
		t.Fatalf("landscape image lost aspect ratio: got %.1fx%.1f (ratio %.3f, want %.3f)",
			lInfo.Bounds.W, lInfo.Bounds.H, lInfo.Bounds.W/lInfo.Bounds.H, 2560.0/1440.0)
	}

	// Activate portrait video and verify stage height + slimmed card width stay within bounds.
	portraitPlayer, err := ui.NewVideoPlayer(&sizedTestVideoDecoder{w: 180, h: 390})
	if err != nil {
		t.Fatal(err)
	}
	portraitPlayer.Pause()
	defer portraitPlayer.Close()
	vInfo, err := os.Stat(portraitVid)
	if err != nil {
		t.Fatal(err)
	}
	a.markdown().InlineVideo = markdownui.InlineVideoState{
		Key:     chatID + "|4|0|" + portraitVid,
		Path:    portraitVid,
		ModTime: vInfo.ModTime(),
		Player:  portraitPlayer,
	}
	tt.Frame()
	tt.Frame()

	stageInfo, ok := tt.AccessByRole(ui.RoleButton, videoAlt)
	if !ok {
		t.Fatalf("expected active portrait video stage button %q, got texts: %v", videoAlt, tt.Texts())
	}
	if stageInfo.Bounds.W > markdownui.InlineMarkdownVideoMinActiveWidth+4 {
		t.Fatalf("expected portrait video card width capped near %.0f, got %.1f", markdownui.InlineMarkdownVideoMinActiveWidth, stageInfo.Bounds.W)
	}
	if stageInfo.Bounds.H > markdownui.InlineMarkdownVideoMaxStageHeight+2 {
		t.Fatalf("expected portrait video stage height <= %.0f, got %.1f", markdownui.InlineMarkdownVideoMaxStageHeight, stageInfo.Bounds.H)
	}

	if renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); renderDir != "" {
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeShot := func(name string) {
			f, err := os.Create(filepath.Join(renderDir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		pv.Scroll.Y = 0
		tt.Frame()
		writeShot("md-media-bounds-top-light.png")
		pv.Scroll.Y = 380
		tt.Frame()
		writeShot("md-media-bounds-bottom-light.png")
		a.prefs.Interface.Scheme = 2
		tt.SetDark(true)
		pv.Scroll.Y = 0
		tt.Frame()
		writeShot("md-media-bounds-top-dark.png")
	}
}
