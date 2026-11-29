package media

import (
	"image"
	"image/color"
	"testing"

	"kong/internal/imageeditor"
)

func makeTestRGBA(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: 48, G: 52, B: 64, A: 255})
		}
	}
	return img
}

func TestEditorUndoRedoRotateCropAndInlineText(t *testing.T) {
	h := newFakeHost()
	ctr := New(h)
	st := &ctr.Editor
	st.Open = true
	st.baseRGBA = makeTestRGBA(400, 200)
	st.Crop = imageeditor.FullNormRect()
	st.rebuildWorkingImage()

	if st.hasEdits() {
		t.Fatal("fresh editor should have no edits")
	}

	// 1. Rotate 90 CW changes dimensions and supports undo/redo.
	st.rotate90CW()
	if st.Rotation != 90 || st.WorkingRGBA.Bounds().Dx() != 200 || st.WorkingRGBA.Bounds().Dy() != 400 {
		t.Fatalf("unexpected rotated bounds: rot=%d bounds=%v", st.Rotation, st.WorkingRGBA.Bounds())
	}
	st.applyCropAspect(imageeditor.Crop1x1)
	cropPx := st.Crop.PixelBounds(200, 400)
	if cropPx.Dx() != 200 || cropPx.Dy() != 200 {
		t.Fatalf("expected 200x200 1:1 crop, got %dx%d", cropPx.Dx(), cropPx.Dy())
	}

	if !st.undo() {
		t.Fatal("expected undo after aspect crop")
	}
	if !st.Crop.IsFull() {
		t.Fatalf("expected undo to restore full crop, got %+v", st.Crop)
	}
	if !st.redo() {
		t.Fatal("expected redo to restore 1:1 crop")
	}
	if !st.resetAll() {
		t.Fatal("expected resetAll to clear edits")
	}
	if st.hasEdits() {
		t.Fatal("expected hasEdits() false after resetAll")
	}

	// 2. Step pin numbering increments cleanly and responds to undo.
	st.pushUndo()
	st.Annotations = append(st.Annotations, imageeditor.Annotation{Kind: imageeditor.ToolStep, StepNum: st.nextStepNumber()})
	if st.nextStepNumber() != 2 {
		t.Fatalf("expected nextStepNumber=2, got %d", st.nextStepNumber())
	}

	// 3. Inline text commit creates annotation; empty draft deletes existing annotation.
	st.TextEdit.EditingText = true
	st.TextEdit.editingTextIdx = -1
	st.TextEdit.EditingTextKind = imageeditor.ToolText
	st.TextEdit.textPos = [2]float32{0.5, 0.5}
	st.TextEdit.textDraft = "Hello"
	st.commitInlineText()
	if len(st.Annotations) != 2 || st.Annotations[1].Text != "Hello" {
		t.Fatalf("expected committed text annotation, got %+v", st.Annotations)
	}

	st.TextEdit.EditingText = true
	st.TextEdit.editingTextIdx = 1
	st.TextEdit.textDraft = "   "
	st.commitInlineText()
	if len(st.Annotations) != 1 {
		t.Fatalf("expected empty edit commit to delete annotation, got %+v", st.Annotations)
	}
}

func TestControllerModalAndVideoLightboxLifecycle(t *testing.T) {
	h := newFakeHost()
	ctr := New(h)
	if ctr.HasOpenModal() {
		t.Fatal("fresh controller must not report open modal")
	}

	ctr.OpenImagePreview(ImagePreviewOpenOpts{Label: "a.png", Width: 100, Height: 80})
	if !ctr.HasOpenModal() || !ctr.ImagePreview.Open {
		t.Fatal("expected OpenImagePreview to open modal")
	}
	ctr.CloseImagePreview()
	if ctr.HasOpenModal() {
		t.Fatal("expected CloseImagePreview to clear modal")
	}

	ctr.OpenVideoPreview(VideoPreviewOpenOpts{Path: ""})
	if !ctr.VideoPreview.Open || h.stoppedAudio != 1 || h.pausedInline != 1 || h.pausedExplorer != 1 {
		t.Fatalf("unexpected OpenVideoPreview side effects: open=%v host=%+v", ctr.VideoPreview.Open, h)
	}
	ctr.toggleVideoPreviewFullScreen()
	if !ctr.VideoPreview.Fullscreen {
		t.Fatal("expected toggleVideoPreviewFullScreen to enable fullscreen")
	}
	ctr.CloseVideoPreview()
	if ctr.VideoPreview.Open {
		t.Fatal("expected CloseVideoPreview to close overlay")
	}
}
