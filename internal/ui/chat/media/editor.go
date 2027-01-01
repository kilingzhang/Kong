package media

import (
	"context"
	"image"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/imageeditor"
)

const (
	maxUndoSteps = 40
	// editorSwipeEdge is where a swipe back may start on the phone: left of
	// the picture.
	editorSwipeEdge = float32(16)
)

// EditorState holds active image editor modal state, annotations, crop, and undo history.
type EditorState struct {
	Open             bool
	InSettingsWindow bool
	Loading          bool
	Saving           bool
	errKind          string // "", "load", "save"
	Target           EditTarget
	label            string
	baseRGBA         *image.RGBA
	WorkingRGBA      *image.RGBA
	workingBitmap    *ui.Bitmap
	mosaicGrid       imageeditor.MosaicGrid
	Rotation         int // 0, 90, 180, 270 clockwise
	Crop             imageeditor.NormRect
	cropAspect       imageeditor.CropAspect
	Annotations      []imageeditor.Annotation
	undoStack        []imageeditor.Snapshot
	redoStack        []imageeditor.Snapshot
	Tool             imageeditor.Tool
	ColorIdx         int
	SizeIdx          int // 0=Small, 1=Medium, 2=Large
	TextFillBg       bool
	dragging         bool
	activeAnn        *imageeditor.Annotation
	activeMosaicSet  map[imageeditor.Cell]struct{}
	cropHandle       imageeditor.CropHandle
	cropDragStart    [2]float32
	cropBeforeDrag   imageeditor.NormRect
	TextEdit         TextEditState
	cancelLoad       func()
	cancelSave       func()
}

// TextEditState tracks inline text/callout editing and selection inside EditorState.
type TextEditState struct {
	selectedTextIdx int // -1 when none (used for Text, Step, and Callout annotations)
	draggingText    bool
	dragAnnPart     int // 1 = body/position move, 2 = callout pointer tip move
	textDragStart   [2]float32
	textOrigPos     [2]float32
	textMoved       bool
	EditingText     bool
	editingTextIdx  int // -1 for new text/callout, >=0 for editing existing annotation
	EditingTextKind imageeditor.Tool
	calloutTip      [2]float32
	textPos         [2]float32
	textDraft       string
}

func (st *EditorState) nextStepNumber() int {
	maxNum := 0
	for _, ann := range st.Annotations {
		if ann.Kind == imageeditor.ToolStep && ann.StepNum > maxNum {
			maxNum = ann.StepNum
		}
	}
	return maxNum + 1
}

func (st *EditorState) hasEdits() bool {
	return st.Rotation != 0 || !st.Crop.IsFull() || len(st.Annotations) > 0
}

// untouched reports whether leaving the editor loses nothing.
func (st *EditorState) untouched() bool {
	return !st.Saving && !st.TextEdit.EditingText && !st.hasEdits() && len(st.undoStack) == 0
}

func (st *EditorState) snapshot() imageeditor.Snapshot {
	return imageeditor.Snapshot{
		Rotation:    st.Rotation,
		Crop:        st.Crop,
		Annotations: imageeditor.CloneAnnotations(st.Annotations),
	}
}

func (st *EditorState) pushUndo() {
	st.undoStack = append(st.undoStack, st.snapshot())
	if len(st.undoStack) > maxUndoSteps {
		st.undoStack = st.undoStack[len(st.undoStack)-maxUndoSteps:]
	}
	st.redoStack = nil
}

func (st *EditorState) rebuildWorkingImage() {
	if st.baseRGBA == nil {
		return
	}
	steps := ((st.Rotation % 360) + 360) % 360 / 90
	st.WorkingRGBA = imageeditor.RotateRGBA90CW(st.baseRGBA, steps)
	st.workingBitmap = ui.NewBitmap(st.WorkingRGBA)
	st.mosaicGrid = imageeditor.BuildMosaicGrid(st.WorkingRGBA)
	for i := range st.Annotations {
		if st.Annotations[i].Kind == imageeditor.ToolMosaic {
			st.Annotations[i].MosaicCells = imageeditor.CollectMosaicCells(
				st.mosaicGrid,
				st.Annotations[i].Points,
				imageeditor.MosaicRadiusNorm(st.Annotations[i].SizeIdx),
			)
		}
	}
}

func (st *EditorState) applySnapshot(snap imageeditor.Snapshot) {
	rotChanged := st.Rotation != snap.Rotation
	st.Rotation = snap.Rotation
	st.Crop = snap.Crop
	st.Annotations = imageeditor.CloneAnnotations(snap.Annotations)
	st.TextEdit.selectedTextIdx = -1
	st.TextEdit.EditingText = false
	st.TextEdit.editingTextIdx = -1
	st.TextEdit.textDraft = ""
	if rotChanged {
		st.rebuildWorkingImage()
	}
}

func (st *EditorState) undo() bool {
	if len(st.undoStack) == 0 {
		return false
	}
	prev := st.undoStack[len(st.undoStack)-1]
	st.undoStack = st.undoStack[:len(st.undoStack)-1]
	st.redoStack = append(st.redoStack, st.snapshot())
	st.applySnapshot(prev)
	return true
}

func (st *EditorState) redo() bool {
	if len(st.redoStack) == 0 {
		return false
	}
	next := st.redoStack[len(st.redoStack)-1]
	st.redoStack = st.redoStack[:len(st.redoStack)-1]
	st.undoStack = append(st.undoStack, st.snapshot())
	st.applySnapshot(next)
	return true
}

func (st *EditorState) resetAll() bool {
	if !st.hasEdits() {
		return false
	}
	st.commitInlineText()
	st.pushUndo()
	rotChanged := st.Rotation != 0
	st.Rotation = 0
	st.Crop = imageeditor.FullNormRect()
	st.cropAspect = imageeditor.CropFree
	st.Annotations = nil
	st.TextEdit.selectedTextIdx = -1
	st.TextEdit.EditingText = false
	st.TextEdit.editingTextIdx = -1
	st.TextEdit.textDraft = ""
	if rotChanged {
		st.rebuildWorkingImage()
	}
	return true
}

func (st *EditorState) rotate90CW() {
	if st.baseRGBA == nil {
		return
	}
	st.commitInlineText()
	st.pushUndo()
	st.Rotation = (st.Rotation + 90) % 360
	st.Crop = imageeditor.RotateNormRectCW(st.Crop)
	for i := range st.Annotations {
		ann := &st.Annotations[i]
		ann.Start = imageeditor.RotateNormPointCW(ann.Start)
		ann.End = imageeditor.RotateNormPointCW(ann.End)
		for j := range ann.Points {
			ann.Points[j] = imageeditor.RotateNormPointCW(ann.Points[j])
		}
	}
	st.rebuildWorkingImage()
}

// selected is the text, the number or the callout that is chosen, or nil.
func (st *EditorState) selected() *imageeditor.Annotation {
	i := st.TextEdit.selectedTextIdx
	if i < 0 || i >= len(st.Annotations) || !imageeditor.IsSelectableAnnotationKind(st.Annotations[i].Kind) || st.TextEdit.EditingText {
		return nil
	}
	return &st.Annotations[i]
}

// restyle gives what is chosen, too, the look that change says.
func (st *EditorState) restyle(change func(ann *imageeditor.Annotation)) {
	if st.selected() != nil {
		st.pushUndo()
		change(st.selected())
	}
}

func (st *EditorState) commitInlineText() {
	if !st.TextEdit.EditingText {
		return
	}
	trimmed := strings.TrimSpace(st.TextEdit.textDraft)
	idx := st.TextEdit.editingTextIdx
	kind := st.TextEdit.EditingTextKind
	if kind != imageeditor.ToolCallout {
		kind = imageeditor.ToolText
	}
	pos := st.TextEdit.textPos
	tip := st.TextEdit.calloutTip
	colorIdx := st.ColorIdx
	sizeIdx := st.SizeIdx
	fillBg := st.TextFillBg

	st.TextEdit.EditingText = false
	st.TextEdit.editingTextIdx = -1
	st.TextEdit.EditingTextKind = imageeditor.ToolText
	st.TextEdit.textDraft = ""

	if idx >= 0 && idx < len(st.Annotations) && (st.Annotations[idx].Kind == imageeditor.ToolText || st.Annotations[idx].Kind == imageeditor.ToolCallout) {
		if trimmed == "" {
			st.pushUndo()
			st.Annotations = append(st.Annotations[:idx], st.Annotations[idx+1:]...)
			st.TextEdit.selectedTextIdx = -1
			return
		}
		cur := &st.Annotations[idx]
		if cur.Text != trimmed || cur.ColorIdx != colorIdx || cur.SizeIdx != sizeIdx || (cur.Kind == imageeditor.ToolText && cur.TextFillBg != fillBg) {
			st.pushUndo()
			st.Annotations[idx].Text = trimmed
			st.Annotations[idx].ColorIdx = colorIdx
			st.Annotations[idx].SizeIdx = sizeIdx
			if cur.Kind == imageeditor.ToolText {
				st.Annotations[idx].TextFillBg = fillBg
			}
		}
		st.TextEdit.selectedTextIdx = idx
		return
	}
	if trimmed == "" {
		return
	}
	st.pushUndo()
	if kind == imageeditor.ToolCallout {
		st.Annotations = append(st.Annotations, imageeditor.Annotation{
			Kind:     imageeditor.ToolCallout,
			ColorIdx: colorIdx,
			SizeIdx:  sizeIdx,
			Start:    tip,
			End:      pos,
			Text:     trimmed,
		})
	} else {
		st.Annotations = append(st.Annotations, imageeditor.Annotation{
			Kind:       imageeditor.ToolText,
			ColorIdx:   colorIdx,
			SizeIdx:    sizeIdx,
			Start:      pos,
			Text:       trimmed,
			TextFillBg: fillBg,
		})
	}
	st.TextEdit.selectedTextIdx = len(st.Annotations) - 1
}

func (st *EditorState) cancelInlineText() {
	st.TextEdit.EditingText = false
	st.TextEdit.editingTextIdx = -1
	st.TextEdit.EditingTextKind = imageeditor.ToolText
	st.TextEdit.textDraft = ""
}

func (st *EditorState) deleteSelectedText() bool {
	idx := st.TextEdit.selectedTextIdx
	if idx < 0 || idx >= len(st.Annotations) || !imageeditor.IsSelectableAnnotationKind(st.Annotations[idx].Kind) {
		return false
	}
	st.pushUndo()
	st.Annotations = append(st.Annotations[:idx], st.Annotations[idx+1:]...)
	st.TextEdit.selectedTextIdx = -1
	return true
}

func (c *Controller) openEditorWithLoader(target EditTarget, label string, inSettings bool, load func() (*image.RGBA, error)) {
	if c == nil {
		return
	}
	if c.ImagePreview.Open {
		c.CloseImagePreview()
	}
	if c.Editor.Open {
		c.CloseEditor()
	}
	c.Editor = EditorState{
		Open:             true,
		InSettingsWindow: inSettings,
		Loading:          true,
		Target:           target,
		label:            label,
		Crop:             imageeditor.FullNormRect(),
		Tool:             imageeditor.ToolBrush,
		ColorIdx:         0,
		SizeIdx:          1,
		TextEdit: TextEditState{
			selectedTextIdx: -1,
			editingTextIdx:  -1,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	c.Editor.cancelLoad = cancel

	publish := func(rgba *image.RGBA, err error) {
		if ctx.Err() != nil {
			return
		}
		st := &c.Editor
		if !st.Open {
			return
		}
		st.cancelLoad = nil
		cancel()
		st.Loading = false
		if err != nil || rgba == nil {
			st.errKind = "load"
			c.invalidateAll()
			return
		}
		st.baseRGBA = rgba
		st.rebuildWorkingImage()
		c.invalidateAll()
	}

	if c.host == nil || !c.host.IsRuntimeReady() {
		rgba, err := load()
		publish(rgba, err)
		return
	}

	c.invalidateAll()
	go func() {
		rgba, err := load()
		mygo.RunOnMain(func() { publish(rgba, err) })
	}()
}

// OpenEditorForComposer opens the image editor for a composer image attachment.
func (c *Controller) OpenEditorForComposer(blockID string, mediaIdx int, m agentproto.MediaInput, label string) {
	if c == nil || c.host == nil || blockID == "" {
		return
	}
	serverID := c.host.BlockWorkspaceServerID(blockID)
	target := EditTarget{
		BlockID:  blockID,
		MediaIdx: mediaIdx,
		ServerID: serverID,
		Media:    m,
	}
	c.openEditorWithLoader(target, label, false, func() (*image.RGBA, error) {
		data, ext, err := c.host.ReadEditorSourceBytes(serverID, m)
		if err != nil {
			return nil, err
		}
		return imageeditor.DecodeRGBA(data, ext)
	})
}

// OpenEditorForFeedbackAttachment opens the image editor for a feedback screenshot attachment.
func (c *Controller) OpenEditorForFeedbackAttachment(attID string) {
	if c == nil || c.host == nil || attID == "" {
		return
	}
	name, dataCopy, isImage, inSettings, ok := c.host.LookupFeedbackAttachment(attID)
	if !ok || !isImage || len(dataCopy) == 0 {
		return
	}
	ext := filepath.Ext(name)
	c.openEditorWithLoader(EditTarget{FeedbackAttID: attID}, name, inSettings, func() (*image.RGBA, error) {
		return imageeditor.DecodeRGBA(dataCopy, ext)
	})
}

// CloseEditor cancels pending load/save work and resets editor modal state.
func (c *Controller) CloseEditor() {
	if c == nil {
		return
	}
	st := &c.Editor
	if st.cancelLoad != nil {
		st.cancelLoad()
	}
	if st.cancelSave != nil {
		st.cancelSave()
	}
	c.Editor = EditorState{
		Crop: imageeditor.FullNormRect(),
		TextEdit: TextEditState{
			selectedTextIdx: -1,
			editingTextIdx:  -1,
		},
	}
	c.invalidateAll()
}

func (c *Controller) saveEditor() {
	if c == nil {
		return
	}
	st := &c.Editor
	if !st.Open || st.Loading || st.Saving {
		return
	}
	st.commitInlineText()
	if !st.hasEdits() {
		c.CloseEditor()
		return
	}
	if st.WorkingRGBA == nil || c.host == nil {
		st.errKind = "save"
		c.invalidateAll()
		return
	}

	st.Saving = true
	st.errKind = ""
	target := st.Target
	isFeedbackTarget := target.FeedbackAttID != ""
	ownerKey := ""
	if !isFeedbackTarget {
		ownerKey = c.host.VoiceOwnerKey(target.BlockID)
	}
	workingRGBA := st.WorkingRGBA
	workingBmp := st.workingBitmap
	mosaic := st.mosaicGrid
	crop := st.Crop
	anns := imageeditor.CloneAnnotations(st.Annotations)

	ctx, cancel := context.WithCancel(context.Background())
	st.cancelSave = cancel

	finish := func(savedPath string, pngBytes []byte, previewBmp *ui.Bitmap, outW, outH int, err error) {
		if ctx.Err() != nil {
			return
		}
		cur := &c.Editor
		cur.cancelSave = nil
		cancel()
		if err != nil || (!isFeedbackTarget && savedPath == "") || (isFeedbackTarget && len(pngBytes) == 0) {
			cur.Saving = false
			cur.errKind = "save"
			c.invalidateAll()
			return
		}
		if isFeedbackTarget {
			c.host.ReplaceFeedbackAttachment(target.FeedbackAttID, pngBytes, previewBmp)
		} else {
			c.host.ReplaceComposerImage(target, savedPath, pngBytes, previewBmp, outW, outH)
		}
		c.CloseEditor()
	}

	runExport := func() (string, []byte, *ui.Bitmap, int, int, error) {
		pngBytes, previewBmp, outW, outH, err := imageeditor.ExportPNG(workingRGBA, workingBmp, mosaic, crop, anns)
		if err != nil {
			return "", nil, nil, 0, 0, err
		}
		if isFeedbackTarget {
			return "", pngBytes, previewBmp, outW, outH, nil
		}
		savedPath, err := c.host.SavePastedBytes(ownerKey, "edited", ".png", pngBytes)
		if err != nil {
			return "", nil, nil, 0, 0, err
		}
		return savedPath, pngBytes, previewBmp, outW, outH, nil
	}

	if !c.host.IsRuntimeReady() {
		savedPath, pngBytes, previewBmp, outW, outH, err := runExport()
		finish(savedPath, pngBytes, previewBmp, outW, outH, err)
		return
	}

	c.invalidateAll()
	go func() {
		savedPath, pngBytes, previewBmp, outW, outH, err := runExport()
		mygo.RunOnMain(func() { finish(savedPath, pngBytes, previewBmp, outW, outH, err) })
	}()
}
