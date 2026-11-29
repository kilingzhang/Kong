package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestAgentPreviewAnimatedGIF(t *testing.T) {
	_, a, tt, _, _, blockID := newM2AppHarness(t, nil)
	defer a.closeImagePreview()
	area := image.Rect(0, 0, 180, 120)
	var data bytes.Buffer
	if err := gif.EncodeAll(&data, &gif.GIF{
		Image: []*image.Paletted{
			image.NewPaletted(area, color.Palette{color.RGBA{R: 255, A: 255}}),
			image.NewPaletted(area, color.Palette{color.RGBA{B: 255, A: 255}}),
		},
		Delay: []int{20, 20},
	}); err != nil {
		t.Fatal(err)
	}
	const name = "preview-animation.gif"
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.agentPreviewMedia(blockID, "", agentproto.MediaInput{
		Kind: agentproto.MediaKindImage, URL: "data:image/gif;base64," + base64.StdEncoding.EncodeToString(data.Bytes()),
	}, name)
	tt.Frame()
	player := a.agent.mediaModals.imagePreview.gifPlayer
	if player == nil || !player.Playing() || !player.Loop() {
		t.Fatal("expected the GIF preview to start looping")
	}
	img, ok := tt.AccessByRole(ui.RoleImage, name)
	if !ok {
		t.Fatal("expected the animated image in the overlay")
	}
	pixel := func() (r, b uint32) {
		x, y := int(img.Bounds.X+img.Bounds.W/2), int(img.Bounds.Y+img.Bounds.H/2)
		r, _, b, _ = tt.Image().At(x, y).RGBA()
		return r, b
	}
	if r, b := pixel(); r <= b {
		t.Fatal("expected the red first frame")
	}
	deadline := time.Now().Add(time.Second)
	for {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if r, b := pixel(); b > r {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected the GIF to display its blue frame")
		}
		runtime.Gosched()
	}
	saveMMRenderSnapshot(t, tt, "codex_image_preview_gif.png")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if player.Playing() || a.agent.mediaModals.imagePreview.gifPlayer != nil {
		t.Fatal("closing the overlay must stop GIF playback")
	}
}

func TestAgentUserImageAttachmentClickPreview(t *testing.T) {
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	defer a.agentStopAllAudioAndRecording()
	a.material = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	a.motion = int(kit.MotionOff)

	pngBytes := makeM2TestPNG(640, 420, color.RGBA{R: 96, G: 168, B: 232, A: 255})
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.items = append(sv.items, &agentRenderItem{
		ID:     "u-img-preview",
		TurnID: "turn-img-preview",
		Kind:   "user",
		Text:   "黑屏\n\n[Attached image \"image.png\" is saved at: /tmp/image.png]",
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindImage, URL: dataURL, Name: "image.png"},
		},
		Status:    "completed",
		Completed: true,
	})
	a.invalidateAllWindows()

	var tileRect ui.Rect
	found := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if info, ok := tt.AccessByRole(ui.RoleButton, "image.png"); ok && info.Bounds.W > 0 {
			tileRect = info.Bounds
			found = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !found {
		t.Fatalf("expected a clickable image tile labelled image.png, texts=%v", tt.Texts())
	}
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("image preview must stay closed until the tile is clicked")
	}

	tt.Move(tileRect.X+tileRect.W/2, tileRect.Y+tileRect.H/2)
	tt.Frame()
	saveMMRenderSnapshot(t, tt, "codex_image_tile_hover.png")

	tt.ClickAt(tileRect.X+tileRect.W/2, tileRect.Y+tileRect.H/2)
	tt.Frame()
	if !a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected clicking an attached pasted image to open the in-app preview")
	}
	if !tt.HasText("image.png") {
		t.Fatalf("expected the preview caption to show the image name, texts=%v", tt.Texts())
	}
	dims := a.msg().AgentImagePreviewSize(strconv.Itoa(640), strconv.Itoa(420))
	if !tt.HasText(dims) {
		t.Fatalf("expected the preview caption to show %q, texts=%v", dims, tt.Texts())
	}
	saveMMRenderSnapshot(t, tt, "codex_image_preview_classic_light_en.png")

	// Escape closes the preview.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected Escape to close the image preview")
	}
	if tt.HasText(dims) {
		t.Fatalf("expected the preview caption to leave with the overlay, texts=%v", tt.Texts())
	}

	// Clicking the backdrop closes the preview too.
	tt.ClickAt(tileRect.X+tileRect.W/2, tileRect.Y+tileRect.H/2)
	tt.Frame()
	if !a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected the image preview to reopen on a second click")
	}
	tt.ClickAt(6, 6)
	tt.Frame()
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected a backdrop click to close the image preview")
	}

	// The close control follows the live language switch.
	a.setLanguage("zh-Hans")
	tt.ClickAt(tileRect.X+tileRect.W/2, tileRect.Y+tileRect.H/2)
	tt.Frame()
	txZh := a.msg()
	if _, ok := tt.AccessByRole(ui.RoleButton, txZh.AgentImagePreviewClose()); !ok {
		t.Fatalf("expected zh-Hans close control %q, texts=%v", txZh.AgentImagePreviewClose(), tt.Texts())
	}
	a.material = 0
	a.prefs.Interface.Material = 0
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveMMRenderSnapshot(t, tt, "codex_image_preview_glass_dark_zh.png")
	click(t, tt, txZh.AgentImagePreviewClose())
	tt.Frame()
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected the close control to close the image preview")
	}
	a.setLanguage("en")
}

func TestAgentUserLocalImageClickOpensPreview(t *testing.T) {
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	defer a.agentStopAllAudioAndRecording()
	a.material = 1
	a.prefs.Interface.Material = 1
	tt.SetDark(true)
	a.motion = int(kit.MotionOff)

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "diagram.png")
	if err := os.WriteFile(imgPath, makeM2TestPNG(360, 240, color.RGBA{R: 90, G: 200, B: 140, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	sv := a.agent.ensureSessionView(sess.ID)
	sv.items = append(sv.items, &agentRenderItem{
		ID:     "u-img-path",
		TurnID: "turn-img-path",
		Kind:   "user",
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "diagram.png"},
		},
		Status:    "completed",
		Completed: true,
	})
	a.invalidateAllWindows()

	var tileRect ui.Rect
	found := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if info, ok := tt.AccessByRole(ui.RoleButton, "diagram.png"); ok && info.Bounds.W > 0 {
			tileRect = info.Bounds
			found = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !found {
		t.Fatalf("expected a clickable image tile labelled diagram.png, texts=%v", tt.Texts())
	}

	tt.ClickAt(tileRect.X+tileRect.W/2, tileRect.Y+tileRect.H/2)
	tt.Frame()
	if !a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected a local image to open the in-app preview")
	}
	if !tt.HasText("diagram.png") {
		t.Fatalf("expected the preview caption to show the image name, texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected Escape to close the image preview")
	}
}

func TestAgentViewedImageThumbnailUsesRestoredMedia(t *testing.T) {
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	a.setLanguage("zh-Hans")
	a.motion = int(kit.MotionOff)
	const name = "cleaned-up-screenshot.png"
	restored := filepath.Join(t.TempDir(), "restored.png")
	if err := os.WriteFile(restored, makeM2TestPNG(960, 540, color.RGBA{R: 67, G: 125, B: 212, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}
	sv := a.agent.ensureSessionView(sess.ID)
	sv.items = append(sv.items, &agentRenderItem{
		ID: "viewed-screenshot", TurnID: "turn-m2-1", Kind: "image_view",
		Query: name, Status: "completed", Completed: true,
		Media: []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Name: name, Path: restored}},
	})
	sv.contentSeq++
	tt.Frame()

	thumbnail, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPreviewFileTooltip(name))
	if !ok || thumbnail.Bounds.W <= 0 || thumbnail.Bounds.W > 289 || thumbnail.Bounds.H > 161 {
		t.Fatalf("expected a bounded thumbnail from the restored image, got %+v, texts=%v", thumbnail, tt.Texts())
	}
	saveMMRenderSnapshot(t, tt, "codex_viewed_image_thumbnail.png")
	tt.ClickAt(thumbnail.Bounds.X+thumbnail.Bounds.W/2, thumbnail.Bounds.Y+thumbnail.Bounds.H/2)
	tt.Frame()
	if preview := a.agent.mediaModals.imagePreview; !preview.open || preview.label != name || preview.width != 960 || preview.height != 540 {
		t.Fatalf("expected the restored image under the original file name, got open=%v name=%q size=%dx%d", preview.open, preview.label, preview.width, preview.height)
	}
	saveMMRenderSnapshot(t, tt, "codex_viewed_image_overlay.png")
	click(t, tt, a.msg().AgentImagePreviewClose())
	tt.Frame()
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected the close control to dismiss the viewed image overlay")
	}
}

func TestAgentComposerAttachmentsClickPreview(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.agentStopAllAudioAndRecording()
	a.material = 1
	a.prefs.Interface.Material = 1
	tt.SetDark(true)
	a.motion = int(kit.MotionOff)

	pngBytes := makeM2TestPNG(320, 200, color.RGBA{R: 210, G: 140, B: 70, A: 255})
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	pv := a.agent.ensurePaneView(blkID)
	pv.media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindImage, URL: dataURL, Name: "pasted.png"},
	}
	tt.Frame()

	rect := requireButtonByAccessOrText(t, tt, "pasted.png")
	saveMMRenderSnapshot(t, tt, "codex_composer_attachment_chips.png")
	tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
	tt.Frame()
	if !a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected a pasted image chip in the composer to open the in-app preview")
	}
	saveMMRenderSnapshot(t, tt, "codex_composer_image_preview.png")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected Escape to close the composer image preview")
	}

	// A local image chip opens the same in-app preview, not the split pane.
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "draft.png")
	if err := os.WriteFile(imgPath, makeM2TestPNG(200, 120, color.RGBA{R: 120, G: 120, B: 220, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	pv.media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "draft.png"},
	}
	tt.Frame()
	rect = requireButtonByAccessOrText(t, tt, "draft.png")
	tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
	tt.Frame()
	if !a.agent.mediaModals.imagePreview.open {
		t.Fatal("expected a local image chip in the composer to open the in-app preview")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// An audio chip opens the audio preview (file preview player).
	wavPath := filepath.Join(dir, "voice.wav")
	if err := os.WriteFile(wavPath, makeM2TestWAV(600), 0o644); err != nil {
		t.Fatal(err)
	}
	pv.media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalAudio, Path: wavPath, Name: "voice.wav"},
	}
	tt.Frame()
	rect = requireButtonByAccessOrText(t, tt, "voice.wav")
	tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
	tt.Frame()
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("an audio attachment should not open the image preview")
	}
	if fp := waitForFilePreviewPath(t, a, tt, wavPath); fp.Path != wavPath {
		t.Fatalf("expected audio preview to open %q, got %q", wavPath, fp.Path)
	}
	for id, blk := range a.ensureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			a.ensureLayout().closeBlock(id)
			tt.Frame()
		}
	}

	// A file chip opens the file preview pane.
	docPath := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(docPath, []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pv.media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindFile, Path: docPath, Name: "notes.md"},
	}
	tt.Frame()
	rect = requireButtonByAccessOrText(t, tt, "notes.md")
	tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
	tt.Frame()
	if a.agent.mediaModals.imagePreview.open {
		t.Fatal("a file attachment should not open the image preview")
	}
	fp := waitForFilePreviewPath(t, a, tt, docPath)
	if fp.Path != docPath {
		t.Fatalf("expected file preview to open %q, got %q", docPath, fp.Path)
	}
}

func TestAgentFilePreviewImageCentered(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.agentStopAllAudioAndRecording()
	a.material = 1
	a.prefs.Interface.Material = 1
	tt.SetDark(false)
	tt.SetSize(1120, 700)
	a.motion = int(kit.MotionOff)

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "wide-shot.png")
	if err := os.WriteFile(imgPath, makeM2TestPNG(480, 200, color.RGBA{R: 120, G: 170, B: 230, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(blkID, dir, kit.FilePreviewTarget{Path: imgPath})
	fp := waitForFilePreviewPath(t, a, tt, imgPath)
	if fp.KindName != "image" {
		t.Fatalf("expected image file preview, got %+v", fp)
	}
	tt.Frame()
	saveMMRenderSnapshot(t, tt, "codex_file_preview_image_centered.png")
}

func resolveMarkdownImageCandidates(rawURL, baseDir string) []string {
	return resolveMarkdownImageCandidatesForFS(rawURL, baseDir, false)
}
