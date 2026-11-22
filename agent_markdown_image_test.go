package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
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
}
