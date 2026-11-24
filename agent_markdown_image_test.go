package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

func encodeSolidTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMarkdownImageLoaderAndCandidates(t *testing.T) {
	baseDir := t.TempDir()
	spacedDir := filepath.Join(baseDir, "Application Support", "Kong Shots")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(spacedDir, "shot 1.png")
	pngBytes := encodeSolidTestPNG(t, 32, 24, color.RGBA{R: 220, G: 40, B: 40, A: 255})
	if err := os.WriteFile(pngPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	svgPath := filepath.Join(spacedDir, "diagram.svg")
	if err := os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"><rect width="24" height="24" fill="#1e88e5"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := resolveMarkdownImageCandidates("https://example.com/a.png", baseDir); len(got) != 0 {
		t.Fatalf("expected https URL to be rejected, got %v", got)
	}
	if got := resolveMarkdownImageCandidates(filepath.Join(spacedDir, "video.mp4"), baseDir); len(got) != 0 {
		t.Fatalf("expected non-image extension to be rejected, got %v", got)
	}

	a := newApp()
	loader := a.newMarkdownImageLoader(localServerID, nil, baseDir, false)

	// Raw path with spaces
	src, err := loader(pngPath)
	if err != nil || src == nil {
		t.Fatalf("raw path with spaces failed: src=%v err=%v", src, err)
	}

	// Percent-encoded path
	pctPath := strings.ReplaceAll(pngPath, " ", "%20")
	if src, err := loader(pctPath); err != nil || src == nil {
		t.Fatalf("percent-encoded path failed: src=%v err=%v", src, err)
	}

	// file:// URL with %20
	if src, err := loader("file://" + pctPath); err != nil || src == nil {
		t.Fatalf("file:// URL failed: src=%v err=%v", src, err)
	}

	// Relative path to baseDir
	if src, err := loader("Application Support/Kong Shots/shot 1.png"); err != nil || src == nil {
		t.Fatalf("relative path failed: src=%v err=%v", src, err)
	}

	// SVG
	if src, err := loader(svgPath); err != nil || src == nil {
		t.Fatalf("svg load failed: src=%v err=%v", src, err)
	}

	// data:image/png URI
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	if src, err := loader(dataURI); err != nil || src == nil {
		t.Fatalf("data URI load failed: src=%v err=%v", src, err)
	}
}

func TestAgentAssistantMarkdownImagesWithSpaces(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.motion = int(motionOff)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 0
	a.setTestAgentService(h.svc)
	a.agent.daemonLoaded = true
	a.agent.daemon = agentsvc.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Goal 卡片样式布局优化", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	imgDir := filepath.Join(t.TempDir(), "Application Support", "Kong", "scratch", "goal-render")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	img1 := filepath.Join(imgDir, "04b-goal-complete-zh-light.png")
	img2 := filepath.Join(imgDir, "04b-goal-complete-zh-dark.png")
	if err := os.WriteFile(img1, encodeSolidTestPNG(t, 120, 48, color.RGBA{R: 230, G: 45, B: 45, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img2, encodeSolidTestPNG(t, 120, 48, color.RGBA{R: 35, G: 110, B: 235, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.SetSize(960, 720)
	a.bindActivePaneToSession(sess.ID)
	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true

	alt1 := "浅色合并态（默认折叠摘要）"
	alt2 := "深色合并态"
	sv.items = []*agentRenderItem{
		{ID: "u-img", TurnID: "t-img", Kind: "user", Completed: true, Status: "completed", Text: "预览下效果"},
		{
			ID:        "a-img",
			TurnID:    "t-img",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text: "**效果预览**\n" +
				"![" + alt1 + "](" + img1 + ")\n\n" +
				"![" + alt2 + "](" + img2 + ")\n" +
				"**验证**",
		},
	}
	sv.contentSeq++

	deadline := time.Now().Add(2 * time.Second)
	var redPixels, bluePixels int
	var hasAlt1Img, hasAlt2Img bool
	for {
		tt.Frame()
		for _, txt := range tt.Texts() {
			if strings.Contains(txt, "![") {
				t.Fatalf("unexpected raw markdown image syntax rendered as text: %q", txt)
			}
		}

		hasAlt1Img = false
		hasAlt2Img = false
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleImage {
				if info.Name == alt1 {
					hasAlt1Img = true
				}
				if info.Name == alt2 {
					hasAlt2Img = true
				}
			}
		}

		shot := tt.Image()
		redPixels = 0
		bluePixels = 0
		b := shot.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := shot.At(x, y).RGBA()
				r, g, bl = r>>8, g>>8, bl>>8
				if r > 200 && g < 80 && bl < 80 {
					redPixels++
				}
				if bl > 200 && r < 80 && g < 150 {
					bluePixels++
				}
			}
		}
		if hasAlt1Img && hasAlt2Img && redPixels > 100 && bluePixels > 100 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("images did not render in assistant markdown: alt1=%v alt2=%v red=%d blue=%d texts=%v",
				hasAlt1Img, hasAlt2Img, redPixels, bluePixels, tt.Texts())
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Clicking a rendered Markdown image must open the workspace image preview lightbox.
	imgInfo, ok := tt.AccessByRole(ui.RoleImage, alt1)
	if !ok {
		t.Fatalf("expected clickable Markdown image %q", alt1)
	}
	tt.ClickAt(imgInfo.Bounds.X+imgInfo.Bounds.W*0.5, imgInfo.Bounds.Y+imgInfo.Bounds.H*0.5)
	tt.Frame()
	if !a.agent.imagePreview.open || a.agent.imagePreview.label != alt1 || a.agent.imagePreview.width != 120 || a.agent.imagePreview.height != 48 {
		t.Fatalf("expected clicking Markdown image to open lightbox preview, got %+v", a.agent.imagePreview)
	}
	a.closeImagePreview()
	tt.Frame()
}

func TestMarkdownImageCacheInvalidatesOnSamePathContentHashChange(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.motion = int(motionOff)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 0
	a.setTestAgentService(h.svc)
	a.agent.daemonLoaded = true
	a.agent.daemon = agentsvc.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "同名图片覆盖刷新", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	imgDir := filepath.Join(t.TempDir(), "Application Support", "Kong", "scratch")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(imgDir, "same-name.png")
	redBytes := encodeSolidTestPNG(t, 120, 48, color.RGBA{R: 230, G: 45, B: 45, A: 255})
	blueBytes := encodeSolidTestPNG(t, 120, 48, color.RGBA{R: 35, G: 110, B: 235, A: 255})
	if err := os.WriteFile(imgPath, redBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	origInfo, err := os.Stat(imgPath)
	if err != nil {
		t.Fatal(err)
	}

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.SetSize(960, 720)
	a.bindActivePaneToSession(sess.ID)
	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true

	alt := "同名截图"
	sv.items = []*agentRenderItem{
		{ID: "u-same-1", TurnID: "t-same-1", Kind: "user", Completed: true, Status: "completed", Text: "看下第一版"},
		{
			ID:        "a-same-1",
			TurnID:    "t-same-1",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text:      "![" + alt + "](<" + imgPath + ">)",
		},
	}
	sv.contentSeq++

	countPixels := func() (redPixels, bluePixels int) {
		shot := tt.Image()
		b := shot.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := shot.At(x, y).RGBA()
				r, g, bl = r>>8, g>>8, bl>>8
				if r > 200 && g < 80 && bl < 80 {
					redPixels++
				}
				if bl > 200 && r < 80 && g < 150 {
					bluePixels++
				}
			}
		}
		return redPixels, bluePixels
	}

	tt.Frame()
	redPixels, bluePixels := countPixels()
	if redPixels <= 100 || bluePixels != 0 {
		t.Fatalf("initial render want red>100 blue==0, got red=%d blue=%d", redPixels, bluePixels)
	}

	// Overwrite the exact same file path with different image bytes while preserving
	// identical mtime to ensure invalidation is strictly driven by content hash.
	if err := os.WriteFile(imgPath, blueBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(imgPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}

	tt.Frame()
	redPixels, bluePixels = countPixels()
	if bluePixels <= 100 || redPixels != 0 {
		t.Fatalf("after same-path overwrite want blue>100 red==0, got red=%d blue=%d", redPixels, bluePixels)
	}

	// Remove the file and verify the stale image is cleared instead of staying cached.
	if err := os.Remove(imgPath); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	redPixels, bluePixels = countPixels()
	if redPixels != 0 || bluePixels != 0 {
		t.Fatalf("after deleting image want red==0 blue==0, got red=%d blue=%d", redPixels, bluePixels)
	}
}

func TestAgentImageThumbCacheContentHashAndDirtyCheck(t *testing.T) {
	a := newApp()
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "preview.svg")
	svgRed := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"><rect width="24" height="24" fill="#ff0000"/></svg>`)
	svgBlue := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"><rect width="24" height="24" fill="#0000ff"/></svg>`)
	if len(svgRed) != len(svgBlue) {
		t.Fatalf("test fixture expects identical byte length: %d vs %d", len(svgRed), len(svgBlue))
	}
	if err := os.WriteFile(imgPath, svgRed, 0o644); err != nil {
		t.Fatal(err)
	}
	origInfo, err := os.Stat(imgPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Initial load caches decoded source and SHA-256 content hash.
	entry := a.agentLoadImageThumb(imgPath)
	if entry == nil || !entry.ok || entry.src == nil || !entry.hasHash {
		t.Fatalf("expected loaded image thumb with hash, got %+v", entry)
	}
	firstSrc := entry.src
	if entry.contentHash != sha256.Sum256(svgRed) {
		t.Fatalf("unexpected initial contentHash")
	}

	// 2. Unchanged file must keep the exact same ImageSource instance (no wasted re-decode).
	entryAgain := a.agentLoadImageThumb(imgPath)
	if entryAgain != entry || entryAgain.src != firstSrc {
		t.Fatalf("expected unchanged content hash to reuse cached ImageSource without re-decoding")
	}

	// 3. Same path + identical size + identical mtime, but changed content hash -> must reload.
	if err := os.WriteFile(imgPath, svgBlue, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(imgPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	entryUpdated := a.agentLoadImageThumb(imgPath)
	if entryUpdated != entry || !entryUpdated.ok || entryUpdated.src == nil {
		t.Fatalf("expected updated entry after content hash change, got %+v", entryUpdated)
	}
	if entryUpdated.src == firstSrc {
		t.Fatalf("expected new ImageSource after content hash changed on same path")
	}
	if entryUpdated.contentHash != sha256.Sum256(svgBlue) {
		t.Fatalf("expected updated SHA-256 contentHash")
	}

	// 4. Swarm board screenshot loader shares the same content-hash invalidation.
	st := &swarmBoardUIState{seqHandles: make(map[int64]ui.Handle)}
	swarmFirst := a.loadSwarmScreenshotImage(st, imgPath)
	if swarmFirst == nil || swarmFirst != entryUpdated.src {
		t.Fatalf("expected swarm screenshot loader to use hash-validated thumb cache")
	}
	if err := os.WriteFile(imgPath, svgRed, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(imgPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	swarmSecond := a.loadSwarmScreenshotImage(st, imgPath)
	if swarmSecond == nil || swarmSecond == swarmFirst {
		t.Fatalf("expected swarm screenshot loader to refresh when file content hash changes")
	}

	// 5. File preview openTarget also checks content hash for same-path + same-size + same-mtime images.
	fp := &filePreviewPane{}
	fp.openTarget(a, filePreviewTarget{Path: imgPath}, dir)
	if fp.kind != fileKindImage || !fp.hasImgHash || fp.imgHash != sha256.Sum256(svgRed) {
		t.Fatalf("expected filePreviewPane image loaded with red hash, got kind=%v hasHash=%v", fp.kind, fp.hasImgHash)
	}
	fpFirstSrc := fp.imgSrc
	if err := os.WriteFile(imgPath, svgBlue, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(imgPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	fp.openTarget(a, filePreviewTarget{Path: imgPath}, dir)
	if fp.imgHash != sha256.Sum256(svgBlue) || fp.imgSrc == fpFirstSrc {
		t.Fatalf("expected filePreviewPane.openTarget to reload image when content hash changes despite identical size/mtime")
	}
}

func TestRemoteMarkdownImagesAcrossHostSwitchAndReconnect(t *testing.T) {
	// 1. Remote tilde paths must remain "~/..." so the remote kongd expands its own $HOME.
	remoteCands := resolveMarkdownImageCandidatesForFS("~/Library/Application Support/Kong/shot.png", "/remote/Kong", true)
	if len(remoteCands) != 1 || remoteCands[0] != "~/Library/Application Support/Kong/shot.png" {
		t.Fatalf("expected remote ~/ path preserved for remote kongd, got %v", remoteCands)
	}

	// 2. Start a real isolated kongd server representing remote host B ("dev").
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	localState := t.TempDir()
	// Keep remoteState under /tmp so the Unix socket path stays below macOS's 104-byte sun_path limit.
	remoteState, err := os.MkdirTemp("/tmp", "kong-md-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(remoteState) })
	t.Setenv("KONG_STATE_DIR", localState)
	cfg, err := kongd.ResolveConfig(kongd.Config{StateDir: remoteState})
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
	serverExited := false
	defer func() {
		cancel()
		if !serverExited {
			<-done
		}
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case runErr := <-done:
			serverExited = true
			t.Fatalf("remote kongd exited early: %v", runErr)
		default:
		}
		if st, pErr := kongd.ProbeStatus(ctx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	remoteClient, boot, err := kongd.Connect(ctx, kongd.ClientOptions{
		Config:      cfg,
		ClientLabel: "test-remote-md-img",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect remote server: %v", err)
	}
	defer remoteClient.Close(ctx)

	remoteImgDir := filepath.Join(t.TempDir(), "Application Support", "Kong", "scratch", "rd-appmode")
	if err := os.MkdirAll(remoteImgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	remoteImgPath := filepath.Join(remoteImgDir, "rd-desktop-app-library.png")
	if err := os.WriteFile(remoteImgPath, encodeSolidTestPNG(t, 120, 48, color.RGBA{R: 35, G: 110, B: 235, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}

	const sharedProjectRoot = "/Users/dev/Kong"
	a := newApp()
	a.motion = int(motionOff)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 0
	a.server.connected = true
	a.server.status = kongd.ServerStatus{Running: true, HostID: "local-laptop-host"}

	hostARec := kongd.HostRecord{ID: "host-a", Label: "117"}
	hostBRec := kongd.HostRecord{ID: "host-b", Label: "dev", Endpoints: []string{"unix://" + cfg.SocketPath}}
	hostBStatus := boot.ServerStatus
	hostBStatus.HostID = "remote-dev-host"

	sessA := agentsvc.Session{ID: "sess-a", ProjectID: "proj-a", Title: "Host A Session"}
	projA := agentsvc.Project{ID: "proj-a", Name: "Kong", RootPath: sharedProjectRoot}
	sessB := agentsvc.Session{ID: "sess-b", ProjectID: "proj-b", Title: "UURemote 学习"}
	projB := agentsvc.Project{ID: "proj-b", Name: "Kong", RootPath: sharedProjectRoot}

	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{hostARec, hostBRec}
	a.hub.conns["host-a"] = &serverConnState{
		record:    hostARec,
		connected: false,
		status:    kongd.ServerStatus{HostID: "remote-117-host"},
		agentIndex: qualifyAgentIndex("host-a", agentsvc.IndexSnapshot{
			Projects: []agentsvc.Project{projA},
			Sessions: []agentsvc.Session{sessA},
		}),
	}
	a.hub.conns["host-b"] = &serverConnState{
		record:        hostBRec,
		client:        remoteClient,
		connected:     true,
		transportKind: "ssh",
		status:        hostBStatus,
		agentIndex: qualifyAgentIndex("host-b", agentsvc.IndexSnapshot{
			Projects: []agentsvc.Project{projB},
			Sessions: []agentsvc.Session{sessB},
		}),
	}
	a.hub.mu.Unlock()
	a.rebuildMergedAgentIndex()

	qSessA := qualifyServerEntityID("host-a", sessA.ID)
	qSessB := qualifyServerEntityID("host-b", sessB.ID)

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.SetSize(960, 720)

	// Render host-a first so pv.mdOptsLight / mdOptsKeyLight are cached for (blockID, sharedProjectRoot, remoteFS=true).
	a.bindActivePaneToSession(qSessA)
	svA := a.agent.ensureSessionView(qSessA)
	svA.hydrated = true
	svA.items = []*agentRenderItem{
		{ID: "u-a", TurnID: "t-a", Kind: "user", Completed: true, Status: "completed", Text: "hi"},
		{ID: "a-a", TurnID: "t-a", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Host A reply"},
	}
	svA.contentSeq++
	tt.Frame()

	// Switch the exact same pane to host-b with the identical projectRoot and remoteFS=true.
	// Previously, agentMdOptsKey omitted serverID so opts.Block stayed bound to host-a and
	// host-b's Markdown images fell back to placeholder pills.
	a.bindActivePaneToSession(qSessB)
	svB := a.agent.ensureSessionView(qSessB)
	svB.hydrated = true
	alt := "Desktop App Library"
	svB.items = []*agentRenderItem{
		{ID: "u-b", TurnID: "t-b", Kind: "user", Completed: true, Status: "completed", Text: "看快照"},
		{
			ID:        "a-b",
			TurnID:    "t-b",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text:      "快照：\n\n![" + alt + "](<" + remoteImgPath + ">)",
		},
	}
	svB.contentSeq++
	tt.Frame()

	countBlue := func() int {
		shot := tt.Image()
		b := shot.Bounds()
		n := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := shot.At(x, y).RGBA()
				if bl>>8 > 200 && r>>8 < 80 && g>>8 < 150 {
					n++
				}
			}
		}
		return n
	}
	if blue := countBlue(); blue <= 100 {
		t.Fatalf("expected remote host-b Markdown image to render after switching from host-a with same projectRoot, got blue=%d texts=%v", blue, tt.Texts())
	}

	// 3. Background events from an undisplayed session must NOT invalidate the displayed
	// remote session's cached image freshness (prevents remote FSRead storms / flicker
	// while other sessions are working in the background).
	cacheKey := qualifyServerEntityID("host-b", remoteImgPath)
	entry := a.agent.imageThumbCache[cacheKey]
	if entry == nil {
		t.Fatalf("expected thumb cache entry %q", cacheKey)
	}
	stableCheckedAt := time.Now()
	entry.checkedAt = stableCheckedAt
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: qSessA,
		TurnID:    "t-bg",
		Status:    "completed",
	})
	if !entry.checkedAt.Equal(stableCheckedAt) {
		t.Fatal("background turn_completed from an undisplayed session must not clear displayed remote image freshness")
	}
	// A turn_completed on the displayed session itself DOES invalidate freshness for its server.
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: qSessB,
		TurnID:    "t-b",
		Status:    "completed",
	})
	if !entry.checkedAt.IsZero() {
		t.Fatal("displayed session turn_completed should clear its server's image freshness")
	}

	// 4. Reconnecting host-b must clear stale/failed thumb freshness for host-b so it immediately retries.
	entry.ok = false
	entry.src = nil
	entry.hasHash = false
	entry.checkedAt = time.Now()
	a.reattachDisconnectedSessionsForServer("host-b", false)
	if !entry.checkedAt.IsZero() {
		t.Fatal("expected reattachDisconnectedSessionsForServer to clear thumb checkedAt for host-b")
	}
	tt.Frame()
	if blue := countBlue(); blue <= 100 {
		t.Fatalf("expected remote host-b Markdown image to reload after reconnect, got blue=%d", blue)
	}

	// 5. Loopback remote media proxy streams remote video via HTTP Range requests
	// and rejects unauthorized tokens.
	videoPayload := bytes.Repeat([]byte("abcdefgh12345678"), 256)
	remoteVideoPath := filepath.Join(remoteImgDir, "demo.mp4")
	if err := os.WriteFile(remoteVideoPath, videoPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	defer a.closeRemoteMediaProxy()
	streamURL := a.remoteMediaStreamURL("host-b", remoteVideoPath)
	if !strings.HasPrefix(streamURL, "http://127.0.0.1:") {
		t.Fatalf("expected loopback stream URL, got %q", streamURL)
	}
	req, err := http.NewRequest(http.MethodGet, streamURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=32-63")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("range GET %q: %v", streamURL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content from remote media proxy, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("expected Content-Type video/mp4, got %q", ct)
	}
	if len(body) != 32 || !bytes.Equal(body, videoPayload[32:64]) {
		t.Fatalf("unexpected ranged bytes from proxy: len=%d", len(body))
	}
}
