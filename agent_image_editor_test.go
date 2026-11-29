package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
)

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
)

func makeImageEditorStripedTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			if x < w/3 {
				// Alternating 2px black & white vertical stripes to verify mosaic averaging.
				if (x/2)%2 == 0 {
					img.SetRGBA(x, y, color.RGBA{R: 20, G: 20, B: 20, A: 255})
				} else {
					img.SetRGBA(x, y, color.RGBA{R: 240, G: 240, B: 240, A: 255})
				}
			} else {
				// Clean slate-gray canvas on the right 2/3 for annotation color checks.
				img.SetRGBA(x, y, color.RGBA{R: 48, G: 52, B: 64, A: 255})
			}
		}
	}
	// Mark top-left corner in bright cyan so rotation can be verified pixel-accurately.
	for y := range 24 {
		for x := range 24 {
			img.SetRGBA(x, y, color.RGBA{R: 0, G: 220, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decodeTestPNG(t *testing.T, path string) *image.RGBA {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %q: %v", path, err)
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode %q: %v", path, err)
	}
	return imageEditorToRGBA(decoded)
}

func countMatchingPixels(img *image.RGBA, area image.Rectangle, pred func(color.RGBA) bool) int {
	b := area.Intersect(img.Bounds())
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if pred(img.RGBAAt(x, y)) {
				n++
			}
		}
	}
	return n
}

func TestAgentImageEditorEntryPoints(t *testing.T) {
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	defer a.media().CloseImagePreview()
	defer a.media().CloseEditor()
	a.material = 1
	a.prefs.Interface.Material = 1
	tt.SetDark(true)
	a.motion = int(kit.MotionOff)

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "ui-bug.png")
	rawPNG := makeImageEditorStripedTestPNG(t, 420, 260)
	if err := os.WriteFile(imgPath, rawPNG, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Sent chat-history image opens read-only preview (no Edit button).
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID:     "u-sent-img",
		TurnID: "turn-sent-img",
		Kind:   "user",
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "history.png"},
		},
		Status:    "completed",
		Completed: true,
	})
	a.invalidateAllWindows()

	var histRect ui.Rect
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if info, ok := tt.AccessByRole(ui.RoleButton, "history.png"); ok && info.Bounds.W > 0 {
			histRect = info.Bounds
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if histRect.W == 0 {
		t.Fatal("expected sent history image button")
	}
	tt.ClickAt(histRect.X+histRect.W/2, histRect.Y+histRect.H/2)
	tt.Frame()
	if !a.media().ImagePreview.Open {
		t.Fatal("expected history image preview to open")
	}
	if _, hasEdit := tt.AccessByRole(ui.RoleButton, a.msg().AgentImageEdit()); hasEdit {
		t.Fatal("sent chat-history image preview must not show Edit button")
	}
	a.media().CloseImagePreview()
	tt.Frame()

	// 2. Composer image chip has direct Edit button AND opens preview with Edit button.
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "ui-bug.png", Detail: agentproto.ImageDetailHigh},
	}
	pv.Attachments = []string{imgPath}
	tt.Frame()

	// Entry A: Composer chip -> Preview lightbox -> Edit button -> Editor.
	chipRect := requireButtonByAccessOrText(t, tt, "ui-bug.png")
	tt.ClickAt(chipRect.X+chipRect.W/2, chipRect.Y+chipRect.H/2)
	tt.Frame()
	if !a.media().ImagePreview.Open {
		t.Fatal("expected composer image chip click to open preview")
	}
	editInPreview, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentImageEdit())
	if !ok {
		t.Fatalf("expected Edit button in composer image preview, texts=%v", tt.Texts())
	}
	tt.ClickAt(editInPreview.Bounds.X+editInPreview.Bounds.W/2, editInPreview.Bounds.Y+editInPreview.Bounds.H/2)
	tt.Frame()
	if a.media().ImagePreview.Open {
		t.Fatal("preview should close when entering image editor")
	}
	if !a.media().Editor.Open {
		t.Fatal("expected image editor to open from preview Edit button")
	}
	click(t, tt, a.msg().AgentImageEditorCancel())
	tt.Frame()
	if a.media().Editor.Open {
		t.Fatal("Cancel should close image editor")
	}

	// Entry B: Direct Edit button on composer chip.
	directEditLabel := a.msg().AgentImageEdit() + " ui-bug.png"
	directEdit, ok := tt.AccessByRole(ui.RoleButton, directEditLabel)
	if !ok {
		t.Fatalf("expected direct Edit button %q on composer chip", directEditLabel)
	}
	tt.ClickAt(directEdit.Bounds.X+directEdit.Bounds.W/2, directEdit.Bounds.Y+directEdit.Bounds.H/2)
	tt.Frame()
	if !a.media().Editor.Open {
		t.Fatal("expected direct Edit button on composer chip to open image editor")
	}
}

func TestAgentImageEditorToolsUndoRotateCropAndNonDestructiveSave(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	defer a.media().CloseEditor()
	a.material = 1
	a.prefs.Interface.Material = 1
	tt.SetDark(true)
	tt.SetSize(1120, 760)
	a.motion = int(kit.MotionOff)

	dir := t.TempDir()
	origPath := filepath.Join(dir, "screenshot.png")
	origBytes := makeImageEditorStripedTestPNG(t, 480, 300)
	if err := os.WriteFile(origPath, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: origPath, Name: "screenshot.png", Detail: agentproto.ImageDetailHigh},
	}
	pv.Attachments = []string{origPath}
	tt.Frame()

	// Open editor from composer chip.
	a.media().OpenEditorForComposer(blkID, 0, pv.Media[0], "screenshot.png")
	tt.Frame()
	st := &a.media().Editor
	if !st.Open || st.WorkingRGBA == nil {
		t.Fatal("expected image editor to load working image synchronously in test mode")
	}

	dlg, ok := tt.AccessByRole(ui.RoleDialog, a.msg().AgentImageEditorTitle())
	if !ok {
		t.Fatal("expected image editor dialog")
	}
	cancelInfo, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentImageEditorCancel())
	if !ok {
		t.Fatal("expected image editor cancel button")
	}
	imgX := dlg.Bounds.X + (dlg.Bounds.W-480)*0.5
	imgY := cancelInfo.Bounds.Y + cancelInfo.Bounds.H + 10 + 12
	stagePt := func(nx, ny float32) (float32, float32) {
		return imgX + nx*480, imgY + ny*300
	}
	dragNorm := func(pts [][2]float32) {
		x0, y0 := stagePt(pts[0][0], pts[0][1])
		tt.Move(x0, y0)
		tt.Press(x0, y0)
		for _, p := range pts[1:] {
			px, py := stagePt(p[0], p[1])
			tt.Move(px, py)
		}
		xl, yl := stagePt(pts[len(pts)-1][0], pts[len(pts)-1][1])
		tt.Release(xl, yl)
		tt.Frame()
	}

	// 1. Brush stroke (Red, Large).
	click(t, tt, a.msg().AgentImageEditorSizeLarge())
	tt.Frame()
	dragNorm([][2]float32{{0.42, 0.20}, {0.65, 0.25}, {0.82, 0.22}})

	// 2. Rectangle (Blue, Medium).
	click(t, tt, a.msg().AgentImageEditorToolRect())
	click(t, tt, a.msg().AgentImageEditorColorBlue())
	click(t, tt, a.msg().AgentImageEditorSizeMedium())
	tt.Frame()
	dragNorm([][2]float32{{0.45, 0.35}, {0.65, 0.50}, {0.85, 0.65}})

	// 3. Arrow (Green, Medium).
	click(t, tt, a.msg().AgentImageEditorToolArrow())
	click(t, tt, a.msg().AgentImageEditorColorGreen())
	tt.Frame()
	dragNorm([][2]float32{{0.40, 0.85}, {0.51, 0.78}, {0.62, 0.72}})

	// 4. Mosaic over striped left third.
	click(t, tt, a.msg().AgentImageEditorToolMosaic())
	click(t, tt, a.msg().AgentImageEditorSizeLarge())
	tt.Frame()
	dragNorm([][2]float32{{0.16, 0.25}, {0.16, 0.50}, {0.16, 0.75}})

	// 5. Text annotation (Chinese + pill background).
	click(t, tt, a.msg().AgentImageEditorToolText())
	click(t, tt, a.msg().AgentImageEditorColorYellow())
	click(t, tt, a.msg().AgentImageEditorSizeMedium())
	click(t, tt, a.msg().AgentImageEditorTextBgToggle())
	tt.Frame()
	txX, txY := stagePt(0.68, 0.84)
	tt.ClickAt(txX, txY)
	tt.Frame()
	tt.Type("把这里改成蓝色")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(st.Annotations) != 5 {
		t.Fatalf("expected 5 annotations, got %d", len(st.Annotations))
	}

	// Render visual snapshots in EN and zh-Hans while annotations are visible.
	tt.Frame()
	saveMMRenderSnapshot(t, tt, "image_editor_annotations_en.png")
	a.setLanguage("zh-Hans")
	tt.Frame()
	saveMMRenderSnapshot(t, tt, "image_editor_annotations_zh.png")

	// Check Undo & Redo via UI buttons.
	click(t, tt, a.msg().AgentImageEditorUndo())
	tt.Frame()
	if len(st.Annotations) != 4 {
		t.Fatalf("expected Undo to drop text annotation (4 left), got %d", len(st.Annotations))
	}
	click(t, tt, a.msg().AgentImageEditorRedo())
	tt.Frame()
	if len(st.Annotations) != 5 {
		t.Fatalf("expected Redo to restore text annotation (5), got %d", len(st.Annotations))
	}

	// Switch to Crop tool and snapshot crop handles UI.
	click(t, tt, a.msg().AgentImageEditorToolCrop())
	tt.Frame()
	saveMMRenderSnapshot(t, tt, "image_editor_crop_zh.png")
	a.setLanguage("en")
	tt.Frame()

	// Click Done and inspect the exported PNG!
	click(t, tt, a.msg().AgentImageEditorDone())
	tt.Frame()
	if a.media().Editor.Open {
		t.Fatal("expected Done to save and close image editor")
	}

	// Original file on disk must be untouched.
	afterOrigBytes, err := os.ReadFile(origPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(origBytes, afterOrigBytes) {
		t.Fatal("original image file must never be overwritten")
	}

	// Composer attachment must point to new edited PNG while keeping Name & Detail.
	if len(pv.Media) != 1 {
		t.Fatalf("expected 1 composer media item, got %d", len(pv.Media))
	}
	edited := pv.Media[0]
	if edited.Path == origPath || !strings.Contains(filepath.Base(edited.Path), "edited-") {
		t.Fatalf("expected new edited-*.png path, got %q", edited.Path)
	}
	if edited.Name != "screenshot.png" {
		t.Fatalf("expected original display name screenshot.png to be preserved, got %q", edited.Name)
	}
	if edited.Detail != agentproto.ImageDetailHigh {
		t.Fatalf("expected image detail High to be preserved, got %q", edited.Detail)
	}
	if len(pv.Attachments) != 1 || pv.Attachments[0] != edited.Path {
		t.Fatalf("expected pv.attachments synced to [%q], got %v", edited.Path, pv.Attachments)
	}

	exported := decodeTestPNG(t, edited.Path)
	if exported.Bounds().Dx() != 480 || exported.Bounds().Dy() != 300 {
		t.Fatalf("expected 480x300 exported PNG, got %v", exported.Bounds())
	}

	// Verify Red brush pixels rendered in top-right band.
	redPx := countMatchingPixels(exported, image.Rect(190, 45, 410, 95), func(c color.RGBA) bool {
		return c.R > 210 && c.G < 90 && c.B < 90
	})
	if redPx < 30 {
		t.Fatalf("expected red brush stroke pixels, got %d", redPx)
	}

	// Verify Blue rectangle pixels rendered.
	bluePx := countMatchingPixels(exported, image.Rect(205, 95, 420, 210), func(c color.RGBA) bool {
		return c.B > 210 && c.R < 60
	})
	if bluePx < 40 {
		t.Fatalf("expected blue rectangle border pixels, got %d", bluePx)
	}

	// Verify Green arrow pixels rendered.
	greenPx := countMatchingPixels(exported, image.Rect(180, 200, 320, 270), func(c color.RGBA) bool {
		return c.G > 170 && c.R < 100 && c.B < 130
	})
	if greenPx < 30 {
		t.Fatalf("expected green arrow pixels, got %d", greenPx)
	}

	// Verify Mosaic blurred the black/white vertical stripes around x=75, y=150 into mid-gray.
	midGrayPx := countMatchingPixels(exported, image.Rect(68, 120, 88, 180), func(c color.RGBA) bool {
		return c.R >= 100 && c.R <= 165 && c.G >= 100 && c.G <= 165 && c.B >= 100 && c.B <= 165
	})
	if midGrayPx < 100 {
		t.Fatalf("expected mosaic mid-gray averaged pixels over stripes, got %d", midGrayPx)
	}

	// Verify Yellow text pill annotation rendered around bottom-right.
	yellowPx := countMatchingPixels(exported, image.Rect(220, 225, 470, 290), func(c color.RGBA) bool {
		return c.R > 210 && c.G > 170 && c.B < 60
	})
	if yellowPx < 80 {
		t.Fatalf("expected yellow text badge pixels, got %d", yellowPx)
	}
}

func TestAgentImageEditorRotateCropAndDataURI(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	defer a.media().CloseEditor()
	a.motion = int(kit.MotionOff)

	origBytes := makeImageEditorStripedTestPNG(t, 400, 240)
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(origBytes)
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindImage, URL: dataURL, Name: "clipboard.png"},
	}
	tt.Frame()

	a.media().OpenEditorForComposer(blkID, 0, pv.Media[0], "clipboard.png")
	tt.Frame()
	st := &a.media().Editor
	if st.WorkingRGBA == nil || st.WorkingRGBA.Bounds().Dx() != 400 || st.WorkingRGBA.Bounds().Dy() != 240 {
		t.Fatalf("expected 400x240 image loaded from data URI, got %v", st.WorkingRGBA)
	}

	// Rotate 90 deg CW -> 240x400, cyan corner moves from top-left to top-right.
	click(t, tt, a.msg().AgentImageEditorRotate())
	tt.Frame()
	if st.Rotation != 90 {
		t.Fatalf("expected rotation 90, got %d", st.Rotation)
	}
	if st.WorkingRGBA.Bounds().Dx() != 240 || st.WorkingRGBA.Bounds().Dy() != 400 {
		t.Fatalf("expected 240x400 after 90 CW rotation, got %v", st.WorkingRGBA.Bounds())
	}
	topRight := st.WorkingRGBA.RGBAAt(230, 10)
	if topRight.G < 180 || topRight.B < 200 || topRight.R > 40 {
		t.Fatalf("expected cyan corner to rotate to top-right, got %v", topRight)
	}

	// Apply 1:1 square crop (should crop 240x400 -> 240x240).
	click(t, tt, a.msg().AgentImageEditorToolCrop())
	tt.Frame()
	click(t, tt, "1:1")
	tt.Frame()
	cropPx := st.Crop.PixelBounds(240, 400)
	if cropPx.Dx() != 240 || cropPx.Dy() != 240 {
		t.Fatalf("expected 240x240 1:1 crop, got %dx%d", cropPx.Dx(), cropPx.Dy())
	}

	// Test Reset restores full 400x240 unrotated state, then Undo brings crop+rotation back.
	click(t, tt, a.msg().AgentImageEditorReset())
	tt.Frame()
	if st.Rotation != 0 || !st.Crop.IsFull() {
		t.Fatalf("expected Reset to restore rotation=0 and full crop, got rot=%d crop=%+v", st.Rotation, st.Crop)
	}
	click(t, tt, a.msg().AgentImageEditorUndo())
	tt.Frame()
	if st.Rotation != 90 || st.Crop.IsFull() {
		t.Fatalf("expected Undo after Reset to restore rotation=90 and 1:1 crop, got rot=%d crop=%+v", st.Rotation, st.Crop)
	}

	// Save and verify exported file is 240x240 local PNG replacing the data URI.
	click(t, tt, a.msg().AgentImageEditorDone())
	tt.Frame()
	if a.media().Editor.Open {
		t.Fatal("expected editor closed after Done")
	}
	if len(pv.Media) != 1 || pv.Media[0].Kind != agentproto.MediaKindLocalImage || pv.Media[0].Path == "" || pv.Media[0].URL != "" {
		t.Fatalf("expected data URI replaced by local edited PNG, got %+v", pv.Media)
	}
	exported := decodeTestPNG(t, pv.Media[0].Path)
	if exported.Bounds().Dx() != 240 || exported.Bounds().Dy() != 240 {
		t.Fatalf("expected 240x240 exported PNG, got %v", exported.Bounds())
	}
}

func TestAgentImageEditorPointerDragAndInlineText(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	defer a.media().CloseEditor()
	a.material = 1
	a.prefs.Interface.Material = 1
	tt.SetDark(true)
	tt.SetSize(1120, 760)
	a.motion = int(kit.MotionOff)

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "drag-test.png")
	if err := os.WriteFile(imgPath, makeImageEditorStripedTestPNG(t, 440, 280), 0o644); err != nil {
		t.Fatal(err)
	}
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "drag-test.png"},
	}
	pv.Attachments = []string{imgPath}
	tt.Frame()

	a.media().OpenEditorForComposer(blkID, 0, pv.Media[0], "drag-test.png")
	tt.Frame()

	// Locate center of editor dialog (where the canvas stage sits).
	dlg, ok := tt.AccessByRole(ui.RoleDialog, a.msg().AgentImageEditorTitle())
	if !ok {
		t.Fatal("expected image editor dialog")
	}
	cx := dlg.Bounds.X + dlg.Bounds.W*0.5
	cy := dlg.Bounds.Y + dlg.Bounds.H*0.44

	drag := func(x0, y0, x1, y1 float32) {
		tt.Move(x0, y0)
		tt.Press(x0, y0)
		tt.Move((x0+x1)*0.5, (y0+y1)*0.5)
		tt.Move(x1, y1)
		tt.Release(x1, y1)
	}

	// 1. Real pointer drag with Brush tool.
	drag(cx-80, cy-40, cx+80, cy-20)
	tt.Frame()
	if got := len(a.media().Editor.Annotations); got != 1 || a.media().Editor.Annotations[0].Kind != imageeditor.ToolBrush || len(a.media().Editor.Annotations[0].Points) < 2 {
		t.Fatalf("expected 1 multi-point brush annotation from real pointer drag, got %d (%+v)", got, a.media().Editor.Annotations)
	}

	// 2. Real pointer drag with Arrow tool.
	click(t, tt, a.msg().AgentImageEditorToolArrow())
	tt.Frame()
	if a.media().Editor.Tool != imageeditor.ToolArrow {
		t.Fatalf("expected tool to switch to arrow, got %v", a.media().Editor.Tool)
	}
	drag(cx-60, cy+40, cx+70, cy+10)
	tt.Frame()
	if got := len(a.media().Editor.Annotations); got != 2 || a.media().Editor.Annotations[1].Kind != imageeditor.ToolArrow {
		t.Fatalf("expected arrow annotation from real pointer drag, got %d", got)
	}

	// 3. Real click + keyboard typing + Enter with Text tool.
	click(t, tt, a.msg().AgentImageEditorToolText())
	tt.Frame()
	tt.ClickAt(cx, cy+50)
	tt.Frame()
	if !a.media().Editor.TextEdit.EditingText {
		t.Fatal("expected clicking canvas in Text mode to open inline text input")
	}
	tt.Type("Hello Kong")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.media().Editor.TextEdit.EditingText {
		t.Fatal("expected Enter to commit inline text input")
	}
	if got := len(a.media().Editor.Annotations); got != 3 || a.media().Editor.Annotations[2].Text != "Hello Kong" {
		t.Fatalf("expected committed text annotation 'Hello Kong', got %+v", a.media().Editor.Annotations)
	}

	// 4. Keyboard shortcut Cmd+Z undoes the text annotation.
	tt.Key(ui.Super, ui.KeyZ)
	tt.Frame()
	if got := len(a.media().Editor.Annotations); got != 2 {
		t.Fatalf("expected Cmd+Z to undo text annotation, got %d", got)
	}
	// Shift+Cmd+Z redoes it.
	tt.Key(ui.Super|ui.Shift, ui.KeyZ)
	tt.Frame()
	if got := len(a.media().Editor.Annotations); got != 3 {
		t.Fatalf("expected Shift+Cmd+Z to redo text annotation, got %d", got)
	}
}

func TestAgentImageEditorContinuousBrushDragMouseAndTouch(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	defer a.media().CloseEditor()
	a.material = 1
	a.prefs.Interface.Material = 1
	tt.SetDark(true)
	tt.SetSize(1120, 760)
	tt.SetScale(2)
	a.motion = int(kit.MotionOff)

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "brush-drag.png")
	if err := os.WriteFile(imgPath, makeImageEditorStripedTestPNG(t, 480, 300), 0o644); err != nil {
		t.Fatal(err)
	}
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "brush-drag.png"},
	}
	pv.Attachments = []string{imgPath}
	tt.Frame()

	a.media().OpenEditorForComposer(blkID, 0, pv.Media[0], "brush-drag.png")
	tt.Frame()

	dlg, ok := tt.AccessByRole(ui.RoleDialog, a.msg().AgentImageEditorTitle())
	if !ok {
		t.Fatal("expected image editor dialog")
	}
	cx := dlg.Bounds.X + dlg.Bounds.W*0.5
	cy := dlg.Bounds.Y + dlg.Bounds.H*0.44

	// 1. Multi-step mouse drag at 2x Retina scale across 160 DIPs -> must form continuous red stroke.
	x0, y0 := cx-40, cy-30
	x1, y1 := cx+120, cy-10
	tt.Move(x0, y0)
	tt.Press(x0, y0)
	const steps = 16
	for i := 1; i <= steps; i++ {
		f := float32(i) / float32(steps)
		tt.Move(x0+(x1-x0)*f, y0+(y1-y0)*f)
	}
	tt.Release(x1, y1)
	tt.Frame()

	if got := len(a.media().Editor.Annotations); got != 1 {
		t.Fatalf("expected 1 brush annotation from continuous mouse drag, got %d", got)
	}
	pts := a.media().Editor.Annotations[0].Points
	if len(pts) < 10 {
		t.Fatalf("expected >=10 sampled points along continuous mouse drag, got %d", len(pts))
	}
	// Verify continuous red pixels on screen at 25%, 50%, 75% along the stroke (not just dots at endpoints).
	screenImg := tt.Image()
	for _, frac := range []float32{0.25, 0.50, 0.75} {
		sx := int((x0 + (x1-x0)*frac) * 2)
		sy := int((y0 + (y1-y0)*frac) * 2)
		redPx := countMatchingPixels(screenImg, image.Rect(sx-12, sy-12, sx+12, sy+12), func(c color.RGBA) bool {
			return c.R > 200 && c.G < 90 && c.B < 90
		})
		if redPx == 0 {
			t.Fatalf("expected continuous red brush pixels at frac=%.2f (%d,%d)", frac, sx, sy)
		}
	}

	// 2. Touch finger drag across > touchSlop (120 DIPs) must NOT cancel into panning!
	tx0, ty0 := cx-20, cy+20
	tx1, ty1 := cx+100, cy+55
	tt.FingerDown(tx0, ty0)
	for i := 1; i <= 12; i++ {
		f := float32(i) / 12
		tt.FingerMove(tx0+(tx1-tx0)*f, ty0+(ty1-ty0)*f)
	}
	tt.FingerUp(tx1, ty1)
	tt.Frame()

	if got := len(a.media().Editor.Annotations); got != 2 {
		t.Fatalf("expected touch finger drag to commit 2nd brush stroke, got %d", got)
	}
	if gotPts := len(a.media().Editor.Annotations[1].Points); gotPts < 8 {
		t.Fatalf("expected >=8 points along continuous touch brush drag, got %d", gotPts)
	}

	// 3. Touch finger drag with Arrow tool must also drag continuously instead of canceling.
	click(t, tt, a.msg().AgentImageEditorToolArrow())
	tt.Frame()
	tt.FingerDown(cx-30, cy-5)
	for i := 1; i <= 10; i++ {
		f := float32(i) / 10
		tt.FingerMove(cx-30+110*f, cy-5+25*f)
	}
	tt.FingerUp(cx+80, cy+20)
	tt.Frame()
	if got := len(a.media().Editor.Annotations); got != 3 || a.media().Editor.Annotations[2].Kind != imageeditor.ToolArrow {
		t.Fatalf("expected touch finger drag to commit arrow annotation, got %d", got)
	}
}

func TestAgentImageEditorStepPinsAndCalloutAnnotations(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	defer a.media().CloseEditor()
	a.material = 1
	a.prefs.Interface.Material = 1
	tt.SetDark(true)
	tt.SetSize(1120, 760)
	a.motion = int(kit.MotionOff)

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "callout-demo.png")
	if err := os.WriteFile(imgPath, makeImageEditorStripedTestPNG(t, 520, 320), 0o644); err != nil {
		t.Fatal(err)
	}
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "callout-demo.png"},
	}
	pv.Attachments = []string{imgPath}
	tt.Frame()

	a.setLanguage("zh-Hans")
	a.media().OpenEditorForComposer(blkID, 0, pv.Media[0], "callout-demo.png")
	tt.Frame()

	dlg, ok := tt.AccessByRole(ui.RoleDialog, a.msg().AgentImageEditorTitle())
	if !ok {
		t.Fatal("expected image editor dialog")
	}
	cx := dlg.Bounds.X + dlg.Bounds.W*0.5
	cy := dlg.Bounds.Y + dlg.Bounds.H*0.44

	// 1. Numbered pin tool: click twice -> auto-increments #1 and #2.
	click(t, tt, a.msg().AgentImageEditorToolStep())
	tt.Frame()
	tt.ClickAt(cx-110, cy-60)
	tt.Frame()
	tt.ClickAt(cx+40, cy-40)
	tt.Frame()
	st := &a.media().Editor
	if len(st.Annotations) != 2 || st.Annotations[0].Kind != imageeditor.ToolStep || st.Annotations[0].StepNum != 1 || st.Annotations[1].StepNum != 2 {
		t.Fatalf("expected step pins #1 and #2, got %+v", st.Annotations)
	}

	// Undo removes #2; next click places #2 again!
	tt.Key(ui.Super, ui.KeyZ)
	tt.Frame()
	tt.ClickAt(cx+30, cy-55)
	tt.Frame()
	if len(st.Annotations) != 2 || st.Annotations[1].StepNum != 2 {
		t.Fatalf("expected re-placed step pin #2, got %+v", st.Annotations)
	}

	// 2. Callout tool: drag from target point to bubble position, type Chinese note, press Enter.
	click(t, tt, a.msg().AgentImageEditorToolCallout())
	tt.Frame()
	click(t, tt, a.msg().AgentImageEditorColorBlue())
	tt.Frame()

	tipX, tipY := cx-50, cy+45
	bubX, bubY := cx+95, cy+10
	tt.Move(tipX, tipY)
	tt.Press(tipX, tipY)
	tt.Move((tipX+bubX)*0.5, (tipY+bubY)*0.5)
	tt.Move(bubX, bubY)
	tt.Release(bubX, bubY)
	tt.Frame()
	if !st.TextEdit.EditingText || st.TextEdit.EditingTextKind != imageeditor.ToolCallout {
		t.Fatalf("expected callout drag to open inline callout input, editing=%v kind=%v", st.TextEdit.EditingText, st.TextEdit.EditingTextKind)
	}
	tt.Type("这里对齐按钮")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if st.TextEdit.EditingText {
		t.Fatal("expected Enter to commit callout annotation")
	}
	if len(st.Annotations) != 3 || st.Annotations[2].Kind != imageeditor.ToolCallout || st.Annotations[2].Text != "这里对齐按钮" {
		t.Fatalf("expected committed callout annotation, got %+v", st.Annotations)
	}

	// Render visual snapshot of numbered pins + callout annotation in zh-Hans!
	saveMMRenderSnapshot(t, tt, "image_editor_step_callout_zh.png")

	// 3. Export PNG and verify both red step pin pixels and blue callout bubble pixels rendered!
	click(t, tt, a.msg().AgentImageEditorDone())
	tt.Frame()
	if a.media().Editor.Open {
		t.Fatal("expected Done to save and close editor")
	}
	exported := decodeTestPNG(t, pv.Media[0].Path)
	redPx := countMatchingPixels(exported, exported.Bounds(), func(c color.RGBA) bool {
		return c.R > 210 && c.G < 90 && c.B < 90
	})
	if redPx < 200 {
		t.Fatalf("expected red numbered pin badge pixels in exported PNG, got %d", redPx)
	}
	bluePx := countMatchingPixels(exported, exported.Bounds(), func(c color.RGBA) bool {
		return c.B > 210 && c.R < 60
	})
	if bluePx < 400 {
		t.Fatalf("expected blue callout bubble + pointer pixels in exported PNG, got %d", bluePx)
	}
}

func TestAgentImageEditorMobileSmallScreenUX(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	defer a.media().CloseEditor()
	mobile := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	defer func() { a.wsCtrl().NavB.PlatformDesktopOverride = nil }()
	a.wsCtrl().NavA.PhoneOnSessionList = false
	a.material = 1
	a.prefs.Interface.Material = 1
	a.motion = int(kit.MotionOff)

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt.SetPreferences(coarsePrefs)
	tt.SetDark(true)
	tt.SetSize(393, 852)
	tt.SetInsets(59, 0, 34, 0)
	a.setLanguage("zh-Hans")

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "mobile-shot.png")
	if err := os.WriteFile(imgPath, makeImageEditorStripedTestPNG(t, 480, 640), 0o644); err != nil {
		t.Fatal(err)
	}
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Media = []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "mobile-shot.png"},
	}
	pv.Attachments = []string{imgPath}
	tt.Frame()
	tt.Frame()

	// Open image editor on iPhone 16 Pro portrait viewport.
	a.media().OpenEditorForComposer(blkID, 0, pv.Media[0], "mobile-shot.png")
	tt.Frame()
	tt.Frame()

	st := &a.media().Editor
	if !st.Open || st.WorkingRGBA == nil {
		t.Fatal("expected image editor open on mobile")
	}

	// 1. Verify mobile top bar controls fit within 393pt width, respect 59pt SafeTop, and do not overlap.
	topLabels := []string{
		a.msg().AgentImageEditorCancel(),
		a.msg().AgentImageEditorUndo(),
		a.msg().AgentImageEditorRedo(),
		a.msg().AgentImageEditorReset(),
		a.msg().AgentImageEditorDone(),
	}
	var topRects []ui.Rect
	for _, lbl := range topLabels {
		info, ok := tt.AccessByRole(ui.RoleButton, lbl)
		if !ok || info.Bounds.W <= 0 {
			t.Fatalf("missing mobile top bar button %q", lbl)
		}
		if info.Bounds.X < 0 || info.Bounds.X+info.Bounds.W > 393.5 {
			t.Fatalf("top bar button %q overflows 393pt width: %+v", lbl, info.Bounds)
		}
		if info.Bounds.Y < 59 {
			t.Fatalf("top bar button %q invades SafeTop(59): %+v", lbl, info.Bounds)
		}
		for i, prev := range topRects {
			if mobileRectsOverlap(prev, info.Bounds) {
				t.Fatalf("top bar buttons %q and %q overlap: %+v vs %+v", topLabels[i], lbl, prev, info.Bounds)
			}
		}
		topRects = append(topRects, info.Bounds)
	}

	// 2. Verify bottom tool tiles stay on a single horizontal row (never multi-row wrap) with >=48pt touch height.
	brushBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentImageEditorToolBrush())
	if !ok {
		t.Fatal("missing brush button on mobile toolbar")
	}
	stepBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentImageEditorToolStep())
	if !ok {
		t.Fatal("missing step pin button on mobile toolbar")
	}
	calloutBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentImageEditorToolCallout())
	if !ok {
		t.Fatal("missing callout button on mobile toolbar")
	}
	if brushBtn.Bounds.H < 48 || stepBtn.Bounds.H < 48 || calloutBtn.Bounds.H < 48 {
		t.Fatalf("expected >=48pt touch height on mobile tool tiles, got brush=%.1f step=%.1f callout=%.1f",
			brushBtn.Bounds.H, stepBtn.Bounds.H, calloutBtn.Bounds.H)
	}
	if brushBtn.Bounds.Y != stepBtn.Bounds.Y || brushBtn.Bounds.Y != calloutBtn.Bounds.Y {
		t.Fatalf("expected single-row horizontal tool strip, got Ys brush=%.1f step=%.1f callout=%.1f",
			brushBtn.Bounds.Y, stepBtn.Bounds.Y, calloutBtn.Bounds.Y)
	}
	if brushBtn.Bounds.Y+brushBtn.Bounds.H > 852-34+1 {
		t.Fatalf("mobile tool strip invades home indicator SafeBottom(34): %+v", brushBtn.Bounds)
	}

	// 3. Finger-draw a continuous brush stroke + place numbered pin #1 on the mobile canvas.
	stageCenterX := float32(196)
	stageCenterY := float32(410)
	tt.FingerDown(stageCenterX-70, stageCenterY-90)
	for i := 1; i <= 12; i++ {
		f := float32(i) / 12
		tt.FingerMove(stageCenterX-70+140*f, stageCenterY-90+35*f)
	}
	tt.FingerUp(stageCenterX+70, stageCenterY-55)
	tt.Frame()
	if len(st.Annotations) != 1 || st.Annotations[0].Kind != imageeditor.ToolBrush || len(st.Annotations[0].Points) < 8 {
		t.Fatalf("expected continuous finger brush stroke on mobile, got %+v", st.Annotations)
	}

	click(t, tt, a.msg().AgentImageEditorToolStep())
	tt.Frame()
	tt.FingerDown(stageCenterX-55, stageCenterY+10)
	tt.FingerUp(stageCenterX-55, stageCenterY+10)
	tt.Frame()
	if len(st.Annotations) != 2 || st.Annotations[1].Kind != imageeditor.ToolStep || st.Annotations[1].StepNum != 1 {
		t.Fatalf("expected numbered pin #1 on mobile tap, got %+v", st.Annotations)
	}

	// Save visual snapshot of iPhone portrait image editor.
	saveMMRenderSnapshot(t, tt, "image_editor_mobile_iphone_zh.png")

	// 4. Open Callout tool with iOS software keyboard active (SafeBottom=336 -> IMEHeight=302).
	click(t, tt, a.msg().AgentImageEditorToolCallout())
	tt.Frame()
	tt.SetInsets(59, 0, 336, 0)
	tt.Frame()
	if !a.viewport.KeyboardOpen {
		t.Fatalf("expected KeyboardOpen=true when SafeBottom=336, vp=%+v", a.viewport)
	}
	// Tap canvas area above keyboard to start callout.
	tt.FingerDown(stageCenterX-20, 260)
	tt.FingerUp(stageCenterX-20, 260)
	tt.Frame()
	if !st.TextEdit.EditingText || st.TextEdit.EditingTextKind != imageeditor.ToolCallout {
		t.Fatalf("expected callout docked input open, editing=%v kind=%v", st.TextEdit.EditingText, st.TextEdit.EditingTextKind)
	}

	// Verify keyboard-docked confirm button sits cleanly above the 336pt iOS keyboard.
	okBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentImageEditorTextConfirm())
	if !ok {
		t.Fatal("missing confirm button in mobile keyboard-docked bar")
	}
	if okBtn.Bounds.Y+okBtn.Bounds.H > 852-336+2 {
		t.Fatalf("keyboard-docked input bar overlaps iOS keyboard: %+v (limit %.1f)", okBtn.Bounds, float32(852-336))
	}

	// Type Chinese text, then tap Blue color swatch (.KeepFocus must NOT dismiss text editing!).
	tt.Type("这里对齐")
	tt.Frame()
	click(t, tt, a.msg().AgentImageEditorColorBlue())
	tt.Frame()
	if !st.TextEdit.EditingText {
		t.Fatal("tapping color swatch with KeepFocus must not dismiss mobile text input")
	}
	if st.ColorIdx != 3 {
		t.Fatalf("expected blue color index 3, got %d", st.ColorIdx)
	}

	// Save visual snapshot of iPhone portrait with iOS keyboard-docked callout bar & live canvas preview!
	saveMMRenderSnapshot(t, tt, "image_editor_mobile_iphone_keyboard_zh.png")

	// Commit callout via confirm button and dismiss keyboard.
	click(t, tt, a.msg().AgentImageEditorTextConfirm())
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	if st.TextEdit.EditingText {
		t.Fatal("expected confirm button to commit callout")
	}
	if len(st.Annotations) != 3 || st.Annotations[2].Kind != imageeditor.ToolCallout || st.Annotations[2].Text != "这里对齐" || st.Annotations[2].ColorIdx != 3 {
		t.Fatalf("expected committed blue callout, got %+v", st.Annotations)
	}

	// 5. Verify compact iPhone SE (375x667) top bar fits with zero overlap and crop saves cleanly.
	tt.SetSize(375, 667)
	tt.SetInsets(20, 0, 0, 0)
	tt.Frame()
	tt.Frame()
	var seRects []ui.Rect
	for _, lbl := range topLabels {
		info, ok := tt.AccessByRole(ui.RoleButton, lbl)
		if !ok || info.Bounds.X < 0 || info.Bounds.X+info.Bounds.W > 375.5 {
			t.Fatalf("iPhone SE 375pt top bar button %q out of bounds: ok=%v bounds=%+v", lbl, ok, info.Bounds)
		}
		for i, prev := range seRects {
			if mobileRectsOverlap(prev, info.Bounds) {
				t.Fatalf("iPhone SE top bar buttons %q and %q overlap: %+v vs %+v", topLabels[i], lbl, prev, info.Bounds)
			}
		}
		seRects = append(seRects, info.Bounds)
	}

	// Tap Done and verify non-destructive PNG export succeeds.
	click(t, tt, a.msg().AgentImageEditorDone())
	tt.Frame()
	if st.Open {
		t.Fatal("expected Done to save and close mobile image editor")
	}
	if pv.Media[0].Path == imgPath {
		t.Fatal("expected non-destructive save to new edited PNG path")
	}
}

func imageEditorToRGBA(src image.Image) *image.RGBA { return imageeditor.ToRGBA(src) }
