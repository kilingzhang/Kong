package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"image"
	"kong/internal/agentsvc"
	"kong/internal/imageeditor"
	"kong/locales"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type (
	imageEditorTool       = imageeditor.Tool
	imageEditorCropAspect = imageeditor.CropAspect
	imageEditorCropHandle = imageeditor.CropHandle
	imageEditorNormRect   = imageeditor.NormRect
	imageEditorCell       = imageeditor.Cell
	imageEditorAnnotation = imageeditor.Annotation
	imageEditorSnapshot   = imageeditor.Snapshot
	imageEditorMosaicGrid = imageeditor.MosaicGrid
)

const (
	imgToolBrush   = imageeditor.ToolBrush
	imgToolRect    = imageeditor.ToolRect
	imgToolArrow   = imageeditor.ToolArrow
	imgToolStep    = imageeditor.ToolStep
	imgToolCallout = imageeditor.ToolCallout
	imgToolText    = imageeditor.ToolText
	imgToolMosaic  = imageeditor.ToolMosaic
	imgToolCrop    = imageeditor.ToolCrop

	imgCropFree = imageeditor.CropFree
	imgCrop1x1  = imageeditor.Crop1x1
	imgCrop4x3  = imageeditor.Crop4x3
	imgCrop16x9 = imageeditor.Crop16x9

	imgCropHandleNone = imageeditor.CropHandleNone
	imgCropHandleMove = imageeditor.CropHandleMove
	imgCropHandleTL   = imageeditor.CropHandleTL
	imgCropHandleTR   = imageeditor.CropHandleTR
	imgCropHandleBL   = imageeditor.CropHandleBL
	imgCropHandleBR   = imageeditor.CropHandleBR
	imgCropHandleT    = imageeditor.CropHandleT
	imgCropHandleB    = imageeditor.CropHandleB
	imgCropHandleL    = imageeditor.CropHandleL
	imgCropHandleR    = imageeditor.CropHandleR
)

const imageEditorMaxUndo = 40

var imageEditorPalette = imageeditor.Palette

func fullNormRect() imageEditorNormRect { return imageeditor.FullNormRect() }

func cloneImageEditorAnnotations(src []imageEditorAnnotation) []imageEditorAnnotation {
	return imageeditor.CloneAnnotations(src)
}

func imageEditorColorAt(idx int) ui.Color { return imageeditor.ColorAt(idx) }

func imageEditorMosaicRadiusNorm(sizeIdx int) float32 { return imageeditor.MosaicRadiusNorm(sizeIdx) }

func imageEditorTextFontSize(sizeIdx int, refDim float32) float32 {
	return imageeditor.TextFontSize(sizeIdx, refDim)
}

func imageEditorStepRadius(sizeIdx int, refDim float32) float32 {
	return imageeditor.StepRadius(sizeIdx, refDim)
}

func rotateNormPointCW(pt [2]float32) [2]float32 { return imageeditor.RotateNormPointCW(pt) }

func rotateNormRectCW(r imageEditorNormRect) imageEditorNormRect {
	return imageeditor.RotateNormRectCW(r)
}

func isSelectableAnnotationKind(k imageEditorTool) bool {
	return imageeditor.IsSelectableAnnotationKind(k)
}

func imgEditorClamp01(v float32) float32 { return imageeditor.Clamp01(v) }

func rotateRGBA90CW(src *image.RGBA, times int) *image.RGBA {
	return imageeditor.RotateRGBA90CW(src, times)
}

func decodeImageEditorRGBA(data []byte, ext string) (*image.RGBA, error) {
	return imageeditor.DecodeRGBA(data, ext)
}

func buildMosaicGrid(img *image.RGBA) imageEditorMosaicGrid { return imageeditor.BuildMosaicGrid(img) }

func collectMosaicCells(grid imageEditorMosaicGrid, points [][2]float32, radiusNorm float32) []imageEditorCell {
	return imageeditor.CollectMosaicCells(grid, points, radiusNorm)
}

func addMosaicCellsForSegment(grid imageEditorMosaicGrid, a, b [2]float32, radiusNorm float32, seen map[imageEditorCell]struct{}, out *[]imageEditorCell) {
	imageeditor.AddMosaicCellsForSegment(grid, a, b, radiusNorm, seen, out)
}

func paintImageEditorScene(p *ui.Painter, imgRect ui.Rect, bmp *ui.Bitmap, mosaic imageEditorMosaicGrid, annotations []imageEditorAnnotation, active *imageEditorAnnotation, selectedIdx int, hideSelected bool) {
	imageeditor.PaintScene(p, imgRect, bmp, mosaic, annotations, active, selectedIdx, hideSelected)
}

func exportImageEditorPNG(workingRGBA *image.RGBA, workingBmp *ui.Bitmap, mosaic imageEditorMosaicGrid, crop imageEditorNormRect, annotations []imageEditorAnnotation) ([]byte, *ui.Bitmap, int, int, error) {
	return imageeditor.ExportPNG(workingRGBA, workingBmp, mosaic, crop, annotations)
}

type agentImageEditTarget struct {
	blockID       string
	mediaIdx      int
	serverID      string
	media         agentsvc.MediaInput
	feedbackAttID string
}

type agentImageEditor struct {
	open             bool
	inSettingsWindow bool
	loading          bool
	saving           bool
	errKind          string // "", "load", "save"
	target           agentImageEditTarget
	label            string
	baseRGBA         *image.RGBA
	workingRGBA      *image.RGBA
	workingBitmap    *ui.Bitmap
	mosaicGrid       imageEditorMosaicGrid
	rotation         int // 0, 90, 180, 270 clockwise
	crop             imageEditorNormRect
	cropAspect       imageEditorCropAspect
	annotations      []imageEditorAnnotation
	undoStack        []imageEditorSnapshot
	redoStack        []imageEditorSnapshot
	tool             imageEditorTool
	colorIdx         int
	sizeIdx          int // 0=Small, 1=Medium, 2=Large
	textFillBg       bool
	dragging         bool
	activeAnn        *imageEditorAnnotation
	activeMosaicSet  map[imageEditorCell]struct{}
	cropHandle       imageEditorCropHandle
	cropDragStart    [2]float32
	cropBeforeDrag   imageEditorNormRect
	textEdit         imageEditorTextEditState
	optBarScroll     ui.ScrollState
	toolBarScroll    ui.ScrollState
	cancelLoad       func()
	cancelSave       func()
}

type imageEditorTextEditState struct {
	selectedTextIdx int // -1 when none (used for Text, Step, and Callout annotations)
	draggingText    bool
	dragAnnPart     int // 1 = body/position move, 2 = callout pointer tip move
	textDragStart   [2]float32
	textOrigPos     [2]float32
	textMoved       bool
	editingText     bool
	editingTextIdx  int // -1 for new text/callout, >=0 for editing existing annotation
	editingTextKind imageEditorTool
	calloutTip      [2]float32
	textPos         [2]float32
	textDraft       string
	textInputHandle ui.Handle
	textWantFocus   bool
}

func imageEditorColorLabel(tx locales.Messages, idx int) string {
	switch idx {
	case 0:
		return tx.AgentImageEditorColorRed()
	case 1:
		return tx.AgentImageEditorColorYellow()
	case 2:
		return tx.AgentImageEditorColorGreen()
	case 3:
		return tx.AgentImageEditorColorBlue()
	case 4:
		return tx.AgentImageEditorColorPurple()
	case 5:
		return tx.AgentImageEditorColorWhite()
	case 6:
		return tx.AgentImageEditorColorBlack()
	default:
		return tx.AgentImageEditorColorRed()
	}
}

func (st *agentImageEditor) nextStepNumber() int {
	maxNum := 0
	for _, ann := range st.annotations {
		if ann.Kind == imgToolStep && ann.StepNum > maxNum {
			maxNum = ann.StepNum
		}
	}
	return maxNum + 1
}

func (st *agentImageEditor) hasEdits() bool {
	return st.rotation != 0 || !st.crop.IsFull() || len(st.annotations) > 0
}

func (st *agentImageEditor) snapshot() imageEditorSnapshot {
	return imageEditorSnapshot{Rotation: st.rotation,
		Crop:        st.crop,
		Annotations: cloneImageEditorAnnotations(st.annotations),
	}
}

func (st *agentImageEditor) pushUndo() {
	st.undoStack = append(st.undoStack, st.snapshot())
	if len(st.undoStack) > imageEditorMaxUndo {
		st.undoStack = st.undoStack[len(st.undoStack)-imageEditorMaxUndo:]
	}
	st.redoStack = nil
}

func (st *agentImageEditor) rebuildWorkingImage() {
	if st.baseRGBA == nil {
		return
	}
	steps := ((st.rotation % 360) + 360) % 360 / 90
	st.workingRGBA = rotateRGBA90CW(st.baseRGBA, steps)
	st.workingBitmap = ui.NewBitmap(st.workingRGBA)
	st.mosaicGrid = buildMosaicGrid(st.workingRGBA)
	for i := range st.annotations {
		if st.annotations[i].Kind == imgToolMosaic {
			st.annotations[i].MosaicCells = collectMosaicCells(
				st.mosaicGrid,
				st.annotations[i].Points,
				imageEditorMosaicRadiusNorm(st.annotations[i].SizeIdx),
			)
		}
	}
}

func (st *agentImageEditor) applySnapshot(snap imageEditorSnapshot) {
	rotChanged := st.rotation != snap.Rotation
	st.rotation = snap.Rotation
	st.crop = snap.Crop
	st.annotations = cloneImageEditorAnnotations(snap.Annotations)
	st.textEdit.selectedTextIdx = -1
	st.textEdit.editingText = false
	st.textEdit.editingTextIdx = -1
	st.textEdit.textDraft = ""
	if rotChanged {
		st.rebuildWorkingImage()
	}
}

func (st *agentImageEditor) undo() bool {
	if len(st.undoStack) == 0 {
		return false
	}
	prev := st.undoStack[len(st.undoStack)-1]
	st.undoStack = st.undoStack[:len(st.undoStack)-1]
	st.redoStack = append(st.redoStack, st.snapshot())
	st.applySnapshot(prev)
	return true
}

func (st *agentImageEditor) redo() bool {
	if len(st.redoStack) == 0 {
		return false
	}
	next := st.redoStack[len(st.redoStack)-1]
	st.redoStack = st.redoStack[:len(st.redoStack)-1]
	st.undoStack = append(st.undoStack, st.snapshot())
	st.applySnapshot(next)
	return true
}

func (st *agentImageEditor) resetAll() bool {
	if !st.hasEdits() {
		return false
	}
	st.commitInlineText()
	st.pushUndo()
	rotChanged := st.rotation != 0
	st.rotation = 0
	st.crop = fullNormRect()
	st.cropAspect = imgCropFree
	st.annotations = nil
	st.textEdit.selectedTextIdx = -1
	st.textEdit.editingText = false
	st.textEdit.editingTextIdx = -1
	st.textEdit.textDraft = ""
	if rotChanged {
		st.rebuildWorkingImage()
	}
	return true
}

func (st *agentImageEditor) rotate90CW() {
	if st.baseRGBA == nil {
		return
	}
	st.commitInlineText()
	st.pushUndo()
	st.rotation = (st.rotation + 90) % 360
	st.crop = rotateNormRectCW(st.crop)
	for i := range st.annotations {
		ann := &st.annotations[i]
		ann.Start = rotateNormPointCW(ann.Start)
		ann.End = rotateNormPointCW(ann.End)
		for j := range ann.Points {
			ann.Points[j] = rotateNormPointCW(ann.Points[j])
		}
	}
	st.rebuildWorkingImage()
}

func (st *agentImageEditor) commitInlineText() {
	if !st.textEdit.editingText {
		return
	}
	trimmed := strings.TrimSpace(st.textEdit.textDraft)
	idx := st.textEdit.editingTextIdx
	kind := st.textEdit.editingTextKind
	if kind != imgToolCallout {
		kind = imgToolText
	}
	pos := st.textEdit.textPos
	tip := st.textEdit.calloutTip
	colorIdx := st.colorIdx
	sizeIdx := st.sizeIdx
	fillBg := st.textFillBg

	st.textEdit.editingText = false
	st.textEdit.editingTextIdx = -1
	st.textEdit.editingTextKind = imgToolText
	st.textEdit.textDraft = ""
	st.textEdit.textWantFocus = false

	if idx >= 0 && idx < len(st.annotations) && (st.annotations[idx].Kind == imgToolText || st.annotations[idx].Kind == imgToolCallout) {
		if trimmed == "" {
			st.pushUndo()
			st.annotations = append(st.annotations[:idx], st.annotations[idx+1:]...)
			st.textEdit.selectedTextIdx = -1
			return
		}
		cur := &st.annotations[idx]
		if cur.Text != trimmed || cur.ColorIdx != colorIdx || cur.SizeIdx != sizeIdx || (cur.Kind == imgToolText && cur.TextFillBg != fillBg) {
			st.pushUndo()
			st.annotations[idx].Text = trimmed
			st.annotations[idx].ColorIdx = colorIdx
			st.annotations[idx].SizeIdx = sizeIdx
			if cur.Kind == imgToolText {
				st.annotations[idx].TextFillBg = fillBg
			}
		}
		st.textEdit.selectedTextIdx = idx
		return
	}
	if trimmed == "" {
		return
	}
	st.pushUndo()
	if kind == imgToolCallout {
		st.annotations = append(st.annotations, imageEditorAnnotation{
			Kind:     imgToolCallout,
			ColorIdx: colorIdx,
			SizeIdx:  sizeIdx,
			Start:    tip,
			End:      pos,
			Text:     trimmed,
		})
	} else {
		st.annotations = append(st.annotations, imageEditorAnnotation{
			Kind:       imgToolText,
			ColorIdx:   colorIdx,
			SizeIdx:    sizeIdx,
			Start:      pos,
			Text:       trimmed,
			TextFillBg: fillBg,
		})
	}
	st.textEdit.selectedTextIdx = len(st.annotations) - 1
}

func (st *agentImageEditor) cancelInlineText() {
	st.textEdit.editingText = false
	st.textEdit.editingTextIdx = -1
	st.textEdit.editingTextKind = imgToolText
	st.textEdit.textDraft = ""
	st.textEdit.textWantFocus = false
}

func (st *agentImageEditor) deleteSelectedText() bool {
	idx := st.textEdit.selectedTextIdx
	if idx < 0 || idx >= len(st.annotations) || !isSelectableAnnotationKind(st.annotations[idx].Kind) {
		return false
	}
	st.pushUndo()
	st.annotations = append(st.annotations[:idx], st.annotations[idx+1:]...)
	st.textEdit.selectedTextIdx = -1
	return true
}

func (a *app) readImageEditorSourceBytes(serverID string, m agentsvc.MediaInput) ([]byte, string, error) {
	src := agentMediaItemSource(m)
	if src == "" {
		return nil, "", errors.New("empty image source")
	}
	if len(src) >= 11 && strings.EqualFold(src[:11], "data:image/") {
		_, ext, isImg, _, data, ok := decodeAgentDataURI(src)
		if !ok || !isImg || len(data) == 0 {
			return nil, "", errors.New("invalid image data uri")
		}
		return data, ext, nil
	}
	if m.Path != "" {
		sid := normalizeServerID(serverID)
		if a.usesGatewayFS(sid) && a.hasControlBackendFor(sid) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			data, _, truncated, err := a.readNodeFileBytes(ctx, sid, m.Path, filePreviewMaxImageSize)
			cancel()
			if err == nil && !truncated && len(data) > 0 {
				return data, filepath.Ext(m.Path), nil
			}
		}
		data, err := os.ReadFile(m.Path)
		if err != nil {
			return nil, "", err
		}
		return data, filepath.Ext(m.Path), nil
	}
	return nil, "", errors.New("unsupported image source")
}

func (a *app) openImageEditorWithLoader(target agentImageEditTarget, label string, inSettings bool, load func() (*image.RGBA, error)) {
	if a.agent.mediaModals.imagePreview.open {
		a.closeImagePreview()
	}
	if a.agent.mediaModals.imageEditor.open {
		a.closeImageEditor()
	}
	a.agent.mediaModals.imageEditor = agentImageEditor{
		open:             true,
		inSettingsWindow: inSettings,
		loading:          true,
		target:           target,
		label:            label,
		crop:             fullNormRect(),
		tool:             imgToolBrush,
		colorIdx:         0,
		sizeIdx:          1,
		textEdit: imageEditorTextEditState{
			selectedTextIdx: -1,
			editingTextIdx:  -1,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.agent.mediaModals.imageEditor.cancelLoad = cancel

	publish := func(rgba *image.RGBA, err error) {
		if ctx.Err() != nil {
			return
		}
		st := &a.agent.mediaModals.imageEditor
		if !st.open {
			return
		}
		st.cancelLoad = nil
		cancel()
		st.loading = false
		if err != nil || rgba == nil {
			st.errKind = "load"
			a.invalidateAllWindows()
			return
		}
		st.baseRGBA = rgba
		st.rebuildWorkingImage()
		a.invalidateAllWindows()
	}

	if !a.winLifecycle.runtimeReady {
		rgba, err := load()
		publish(rgba, err)
		return
	}

	a.invalidateAllWindows()
	go func() {
		rgba, err := load()
		mygo.RunOnMain(func() { publish(rgba, err) })
	}()
}

func (a *app) openImageEditorForComposer(blockID string, mediaIdx int, m agentsvc.MediaInput, label string) {
	if a == nil || blockID == "" {
		return
	}
	serverID := a.blockWorkspaceServerIDByID(blockID)
	target := agentImageEditTarget{
		blockID:  blockID,
		mediaIdx: mediaIdx,
		serverID: serverID,
		media:    m,
	}
	a.openImageEditorWithLoader(target, label, false, func() (*image.RGBA, error) {
		data, ext, err := a.readImageEditorSourceBytes(serverID, m)
		if err != nil {
			return nil, err
		}
		return decodeImageEditorRGBA(data, ext)
	})
}

func (a *app) openImageEditorForFeedbackAttachment(attID string) {
	if a == nil || attID == "" {
		return
	}
	_, att := a.findFeedbackAttachmentByID(attID)
	if att == nil || !att.IsImage {
		return
	}
	dataCopy, err := readFeedbackAttachmentBytes(att)
	if err != nil || len(dataCopy) == 0 {
		return
	}
	ext := filepath.Ext(att.Name)
	a.openImageEditorWithLoader(agentImageEditTarget{feedbackAttID: att.ID}, att.Name, a.subsystems.feedback.openInSettings, func() (*image.RGBA, error) {
		return decodeImageEditorRGBA(dataCopy, ext)
	})
}

func (a *app) closeImageEditor() {
	st := &a.agent.mediaModals.imageEditor
	if st.cancelLoad != nil {
		st.cancelLoad()
	}
	if st.cancelSave != nil {
		st.cancelSave()
	}
	a.agent.mediaModals.imageEditor = agentImageEditor{
		textEdit: imageEditorTextEditState{
			selectedTextIdx: -1,
			editingTextIdx:  -1,
		},
	}
	a.invalidateAllWindows()
}

func (a *app) saveImageEditor() {
	st := &a.agent.mediaModals.imageEditor
	if !st.open || st.loading || st.saving {
		return
	}
	st.commitInlineText()
	if !st.hasEdits() {
		a.closeImageEditor()
		return
	}
	if st.workingRGBA == nil {
		st.errKind = "save"
		a.invalidateAllWindows()
		return
	}

	st.saving = true
	st.errKind = ""
	target := st.target
	isFeedbackTarget := target.feedbackAttID != ""
	ownerKey := ""
	if !isFeedbackTarget {
		ownerKey = a.agentVoiceOwnerKey(target.blockID)
	}
	workingRGBA := st.workingRGBA
	workingBmp := st.workingBitmap
	mosaic := st.mosaicGrid
	crop := st.crop
	anns := cloneImageEditorAnnotations(st.annotations)

	ctx, cancel := context.WithCancel(context.Background())
	st.cancelSave = cancel

	finish := func(savedPath string, pngBytes []byte, previewBmp *ui.Bitmap, outW, outH int, err error) {
		if ctx.Err() != nil {
			return
		}
		st := &a.agent.mediaModals.imageEditor
		st.cancelSave = nil
		cancel()
		if err != nil || (!isFeedbackTarget && savedPath == "") || (isFeedbackTarget && len(pngBytes) == 0) {
			st.saving = false
			st.errKind = "save"
			a.invalidateAllWindows()
			return
		}
		if isFeedbackTarget {
			a.replaceFeedbackAttachmentImage(target.feedbackAttID, pngBytes, previewBmp)
		} else {
			a.agentReplaceMediaImage(target, savedPath, pngBytes, previewBmp, outW, outH)
		}
		a.closeImageEditor()
	}

	runExport := func() (string, []byte, *ui.Bitmap, int, int, error) {
		pngBytes, previewBmp, outW, outH, err := exportImageEditorPNG(workingRGBA, workingBmp, mosaic, crop, anns)
		if err != nil {
			return "", nil, nil, 0, 0, err
		}
		if isFeedbackTarget {
			return "", pngBytes, previewBmp, outW, outH, nil
		}
		savedPath, err := a.agentSavePastedBytes(ownerKey, "edited", ".png", pngBytes)
		if err != nil {
			return "", nil, nil, 0, 0, err
		}
		return savedPath, pngBytes, previewBmp, outW, outH, nil
	}

	if !a.winLifecycle.runtimeReady {
		savedPath, pngBytes, previewBmp, outW, outH, err := runExport()
		finish(savedPath, pngBytes, previewBmp, outW, outH, err)
		return
	}

	a.invalidateAllWindows()
	go func() {
		savedPath, pngBytes, previewBmp, outW, outH, err := runExport()
		mygo.RunOnMain(func() { finish(savedPath, pngBytes, previewBmp, outW, outH, err) })
	}()
}

func (a *app) agentReplaceMediaImage(
	target agentImageEditTarget,
	savedPath string,
	pngBytes []byte,
	previewBmp *ui.Bitmap,
	outW, outH int,
) {
	if a == nil || target.blockID == "" || savedPath == "" {
		return
	}
	pv := a.agent.panes[target.blockID]
	if pv == nil {
		return
	}
	// Normalize first so indices align with composer chips.
	pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)

	idx := target.mediaIdx
	if idx < 0 || idx >= len(pv.media) || agentMediaItemSource(pv.media[idx]) != agentMediaItemSource(target.media) {
		idx = -1
		wantSrc := agentMediaItemSource(target.media)
		for i, item := range pv.media {
			if agentMediaItemSource(item) == wantSrc {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return
	}

	prev := pv.media[idx]
	displayName := strings.TrimSpace(prev.Name)
	if displayName == "" && prev.Path != "" {
		displayName = filepath.Base(prev.Path)
	}
	if displayName == "" {
		displayName = filepath.Base(savedPath)
	}
	// Remember original media source in memory for potential future reference.
	if a.agent.mediaModals.imageEditorOriginals == nil {
		a.agent.mediaModals.imageEditorOriginals = make(map[string]agentsvc.MediaInput)
	}
	orig := prev
	if prev.Path != "" {
		if rootOrig, ok := a.agent.mediaModals.imageEditorOriginals[prev.Path]; ok {
			orig = rootOrig
		}
	}
	a.agent.mediaModals.imageEditorOriginals[savedPath] = orig

	pv.media[idx] = agentsvc.MediaInput{
		Kind:     agentsvc.MediaKindLocalImage,
		Path:     savedPath,
		Name:     displayName,
		MimeType: "image/png",
		Detail:   prev.Detail,
	}

	// Update pv.attachments so old path is removed and new path is present.
	nextAtts := make([]string, 0, len(pv.attachments)+1)
	seen := make(map[string]struct{}, len(pv.attachments)+1)
	for _, pth := range pv.attachments {
		if prev.Path != "" && pth == prev.Path {
			continue
		}
		if _, dup := seen[pth]; !dup {
			seen[pth] = struct{}{}
			nextAtts = append(nextAtts, pth)
		}
	}
	if _, dup := seen[savedPath]; !dup {
		nextAtts = append(nextAtts, savedPath)
	}
	pv.attachments = nextAtts

	// Seed the thumbnail cache immediately so the composer chip updates with zero flicker.
	if previewBmp != nil {
		if a.agent.statCaches.imageThumbCache == nil {
			a.agent.statCaches.imageThumbCache = make(map[string]*agentThumbEntry)
		}
		now := time.Now()
		entry := &agentThumbEntry{
			loaded:      true,
			ok:          true,
			src:         previewBmp,
			w:           outW,
			h:           outH,
			size:        int64(len(pngBytes)),
			contentHash: sha256.Sum256(pngBytes),
			hasHash:     true,
			checkedAt:   now,
			lastUsedAt:  now,
		}
		sid := normalizeServerID(target.serverID)
		cacheKey := qualifyServerEntityID(sid, savedPath)
		a.agent.statCaches.imageThumbCache[cacheKey] = entry
		a.agent.statCaches.imageThumbCache[savedPath] = entry
	}

	a.syncAgentAttachments()
	a.invalidateAllWindows()
}
