package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

type imageEditorTool int

const (
	imgToolBrush imageEditorTool = iota
	imgToolRect
	imgToolArrow
	imgToolStep
	imgToolCallout
	imgToolText
	imgToolMosaic
	imgToolCrop
)

type imageEditorCropAspect int

const (
	imgCropFree imageEditorCropAspect = iota
	imgCrop1x1
	imgCrop4x3
	imgCrop16x9
)

type imageEditorCropHandle int

const (
	imgCropHandleNone imageEditorCropHandle = iota
	imgCropHandleMove
	imgCropHandleTL
	imgCropHandleTR
	imgCropHandleBL
	imgCropHandleBR
	imgCropHandleT
	imgCropHandleB
	imgCropHandleL
	imgCropHandleR
)

type imageEditorNormRect struct {
	X, Y, W, H float32
}

func fullNormRect() imageEditorNormRect {
	return imageEditorNormRect{X: 0, Y: 0, W: 1, H: 1}
}

func (r imageEditorNormRect) isFull() bool {
	return r.X <= 0.001 && r.Y <= 0.001 && r.W >= 0.999 && r.H >= 0.999
}

func (r imageEditorNormRect) pixelBounds(w, h int) image.Rectangle {
	if w <= 0 || h <= 0 {
		return image.Rectangle{}
	}
	x0 := int(math.Round(float64(r.X) * float64(w)))
	y0 := int(math.Round(float64(r.Y) * float64(h)))
	x1 := int(math.Round(float64(r.X+r.W) * float64(w)))
	y1 := int(math.Round(float64(r.Y+r.H) * float64(h)))
	x0 = max(0, min(w-1, x0))
	y0 = max(0, min(h-1, y0))
	x1 = max(x0+1, min(w, x1))
	y1 = max(y0+1, min(h, y1))
	return image.Rect(x0, y0, x1, y1)
}

type imageEditorCell struct {
	GX, GY int
}

type imageEditorAnnotation struct {
	kind        imageEditorTool
	colorIdx    int
	sizeIdx     int
	points      [][2]float32
	start, end  [2]float32
	stepNum     int
	text        string
	textFillBg  bool
	mosaicCells []imageEditorCell
}

func cloneImageEditorAnnotations(src []imageEditorAnnotation) []imageEditorAnnotation {
	if len(src) == 0 {
		return nil
	}
	out := make([]imageEditorAnnotation, len(src))
	for i, a := range src {
		if len(a.points) > 0 {
			pts := make([][2]float32, len(a.points))
			copy(pts, a.points)
			a.points = pts
		}
		if len(a.mosaicCells) > 0 {
			cells := make([]imageEditorCell, len(a.mosaicCells))
			copy(cells, a.mosaicCells)
			a.mosaicCells = cells
		}
		out[i] = a
	}
	return out
}

type imageEditorSnapshot struct {
	rotation    int
	crop        imageEditorNormRect
	annotations []imageEditorAnnotation
}

type imageEditorMosaicGrid struct {
	cellSize int
	cols     int
	rows     int
	imgW     int
	imgH     int
	colors   []ui.Color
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

	target agentImageEditTarget
	label  string

	baseRGBA      *image.RGBA
	workingRGBA   *image.RGBA
	workingBitmap *ui.Bitmap
	mosaicGrid    imageEditorMosaicGrid

	rotation    int // 0, 90, 180, 270 clockwise
	crop        imageEditorNormRect
	cropAspect  imageEditorCropAspect
	annotations []imageEditorAnnotation
	undoStack   []imageEditorSnapshot
	redoStack   []imageEditorSnapshot

	tool       imageEditorTool
	colorIdx   int
	sizeIdx    int // 0=Small, 1=Medium, 2=Large
	textFillBg bool

	dragging        bool
	activeAnn       *imageEditorAnnotation
	activeMosaicSet map[imageEditorCell]struct{}

	cropHandle     imageEditorCropHandle
	cropDragStart  [2]float32
	cropBeforeDrag imageEditorNormRect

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

	optBarScroll  ui.ScrollState
	toolBarScroll ui.ScrollState

	cancelLoad func()
	cancelSave func()
}

var imageEditorPalette = []ui.Color{
	ui.RGB(255, 59, 48),  // Red (default)
	ui.RGB(255, 204, 0),  // Yellow
	ui.RGB(52, 199, 89),  // Green
	ui.RGB(10, 132, 255), // Blue
	ui.RGB(175, 82, 222), // Purple
	ui.RGB(255, 255, 255),
	ui.RGB(28, 28, 30),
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

func imageEditorColorAt(idx int) ui.Color {
	if idx < 0 || idx >= len(imageEditorPalette) {
		return imageEditorPalette[0]
	}
	return imageEditorPalette[idx]
}

func imageEditorStrokeWidth(sizeIdx int, refDim float32) float32 {
	var frac float32
	var floorVal float32
	switch sizeIdx {
	case 0:
		frac, floorVal = 0.0055, 2.2
	case 2:
		frac, floorVal = 0.0175, 6.5
	default:
		frac, floorVal = 0.0105, 4.0
	}
	return max(floorVal, refDim*frac)
}

func imageEditorMosaicRadiusNorm(sizeIdx int) float32 {
	switch sizeIdx {
	case 0:
		return 0.022
	case 2:
		return 0.056
	default:
		return 0.036
	}
}

func imageEditorTextFontSize(sizeIdx int, refDim float32) float32 {
	var frac float32
	var floorVal float32
	switch sizeIdx {
	case 0:
		frac, floorVal = 0.034, 13
	case 2:
		frac, floorVal = 0.068, 24
	default:
		frac, floorVal = 0.048, 18
	}
	return max(floorVal, refDim*frac)
}

func imageEditorStepRadius(sizeIdx int, refDim float32) float32 {
	var frac float32
	var floorVal float32
	switch sizeIdx {
	case 0:
		frac, floorVal = 0.025, 11
	case 2:
		frac, floorVal = 0.047, 20
	default:
		frac, floorVal = 0.035, 15
	}
	return max(floorVal, refDim*frac)
}

func (st *agentImageEditor) nextStepNumber() int {
	maxNum := 0
	for _, ann := range st.annotations {
		if ann.kind == imgToolStep && ann.stepNum > maxNum {
			maxNum = ann.stepNum
		}
	}
	return maxNum + 1
}

func imageEditorTextInkForFill(bg ui.Color) ui.Color {
	// Perceived luminance (0..255) for crisp white/dark contrast on filled badges & callouts.
	lum := 0.299*float32(bg.R) + 0.587*float32(bg.G) + 0.114*float32(bg.B)
	if lum > 165 {
		return ui.RGB(20, 20, 24)
	}
	return ui.RGB(255, 255, 255)
}

const imageEditorMaxUndo = 50
const imageEditorMaxSide = 4096

func (st *agentImageEditor) hasEdits() bool {
	return st.rotation != 0 || !st.crop.isFull() || len(st.annotations) > 0
}

func (st *agentImageEditor) snapshot() imageEditorSnapshot {
	return imageEditorSnapshot{
		rotation:    st.rotation,
		crop:        st.crop,
		annotations: cloneImageEditorAnnotations(st.annotations),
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
		if st.annotations[i].kind == imgToolMosaic {
			st.annotations[i].mosaicCells = collectMosaicCells(
				st.mosaicGrid,
				st.annotations[i].points,
				imageEditorMosaicRadiusNorm(st.annotations[i].sizeIdx),
			)
		}
	}
}

func (st *agentImageEditor) applySnapshot(snap imageEditorSnapshot) {
	rotChanged := st.rotation != snap.rotation
	st.rotation = snap.rotation
	st.crop = snap.crop
	st.annotations = cloneImageEditorAnnotations(snap.annotations)
	st.selectedTextIdx = -1
	st.editingText = false
	st.editingTextIdx = -1
	st.textDraft = ""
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
	st.selectedTextIdx = -1
	st.editingText = false
	st.editingTextIdx = -1
	st.textDraft = ""
	if rotChanged {
		st.rebuildWorkingImage()
	}
	return true
}

func rotateNormPointCW(pt [2]float32) [2]float32 {
	return [2]float32{1 - pt[1], pt[0]}
}

func rotateNormRectCW(r imageEditorNormRect) imageEditorNormRect {
	return imageEditorNormRect{
		X: imgEditorClamp01(1 - (r.Y + r.H)),
		Y: imgEditorClamp01(r.X),
		W: imgEditorClamp01(r.H),
		H: imgEditorClamp01(r.W),
	}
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
		ann.start = rotateNormPointCW(ann.start)
		ann.end = rotateNormPointCW(ann.end)
		for j := range ann.points {
			ann.points[j] = rotateNormPointCW(ann.points[j])
		}
	}
	st.rebuildWorkingImage()
}

func (st *agentImageEditor) commitInlineText() {
	if !st.editingText {
		return
	}
	trimmed := strings.TrimSpace(st.textDraft)
	idx := st.editingTextIdx
	kind := st.editingTextKind
	if kind != imgToolCallout {
		kind = imgToolText
	}
	pos := st.textPos
	tip := st.calloutTip
	colorIdx := st.colorIdx
	sizeIdx := st.sizeIdx
	fillBg := st.textFillBg

	st.editingText = false
	st.editingTextIdx = -1
	st.editingTextKind = imgToolText
	st.textDraft = ""
	st.textWantFocus = false

	if idx >= 0 && idx < len(st.annotations) && (st.annotations[idx].kind == imgToolText || st.annotations[idx].kind == imgToolCallout) {
		if trimmed == "" {
			st.pushUndo()
			st.annotations = append(st.annotations[:idx], st.annotations[idx+1:]...)
			st.selectedTextIdx = -1
			return
		}
		cur := &st.annotations[idx]
		if cur.text != trimmed || cur.colorIdx != colorIdx || cur.sizeIdx != sizeIdx || (cur.kind == imgToolText && cur.textFillBg != fillBg) {
			st.pushUndo()
			st.annotations[idx].text = trimmed
			st.annotations[idx].colorIdx = colorIdx
			st.annotations[idx].sizeIdx = sizeIdx
			if cur.kind == imgToolText {
				st.annotations[idx].textFillBg = fillBg
			}
		}
		st.selectedTextIdx = idx
		return
	}
	if trimmed == "" {
		return
	}
	st.pushUndo()
	if kind == imgToolCallout {
		st.annotations = append(st.annotations, imageEditorAnnotation{
			kind:     imgToolCallout,
			colorIdx: colorIdx,
			sizeIdx:  sizeIdx,
			start:    tip,
			end:      pos,
			text:     trimmed,
		})
	} else {
		st.annotations = append(st.annotations, imageEditorAnnotation{
			kind:       imgToolText,
			colorIdx:   colorIdx,
			sizeIdx:    sizeIdx,
			start:      pos,
			text:       trimmed,
			textFillBg: fillBg,
		})
	}
	st.selectedTextIdx = len(st.annotations) - 1
}

func (st *agentImageEditor) cancelInlineText() {
	st.editingText = false
	st.editingTextIdx = -1
	st.editingTextKind = imgToolText
	st.textDraft = ""
	st.textWantFocus = false
}

func isSelectableAnnotationKind(k imageEditorTool) bool {
	return k == imgToolText || k == imgToolStep || k == imgToolCallout
}

func (st *agentImageEditor) deleteSelectedText() bool {
	idx := st.selectedTextIdx
	if idx < 0 || idx >= len(st.annotations) || !isSelectableAnnotationKind(st.annotations[idx].kind) {
		return false
	}
	st.pushUndo()
	st.annotations = append(st.annotations[:idx], st.annotations[idx+1:]...)
	st.selectedTextIdx = -1
	return true
}

func imgEditorClamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func imageEditorToRGBA(src image.Image) *image.RGBA {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

func downscaleRGBA(src *image.RGBA, maxSide int) *image.RGBA {
	if src == nil || maxSide <= 0 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= maxSide && h <= maxSide {
		return src
	}
	nw, nh := maxSide, maxSide
	if w > h {
		nh = max(1, h*maxSide/w)
	} else {
		nw = max(1, w*maxSide/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := range nh {
		y0 := y * h / nh
		y1 := max(y0+1, (y+1)*h/nh)
		for x := range nw {
			x0 := x * w / nw
			x1 := max(x0+1, (x+1)*w/nw)
			var sr, sg, sb, sa int
			for sy := y0; sy < y1; sy++ {
				row := src.Pix[sy*src.Stride:]
				for sx := x0; sx < x1; sx++ {
					off := sx * 4
					sr += int(row[off])
					sg += int(row[off+1])
					sb += int(row[off+2])
					sa += int(row[off+3])
				}
			}
			n := (x1 - x0) * (y1 - y0)
			doff := y*dst.Stride + x*4
			dst.Pix[doff] = uint8((sr + n/2) / n)
			dst.Pix[doff+1] = uint8((sg + n/2) / n)
			dst.Pix[doff+2] = uint8((sb + n/2) / n)
			dst.Pix[doff+3] = uint8((sa + n/2) / n)
		}
	}
	return dst
}

func imageEditorEXIFOrientation(jpg []byte) int {
	if len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		return 0
	}
	for i := 2; i+4 <= len(jpg); {
		if jpg[i] != 0xff {
			return 0
		}
		marker, size := jpg[i+1], int(binary.BigEndian.Uint16(jpg[i+2:]))
		if marker == 0xda || size < 2 || i+2+size > len(jpg) {
			return 0
		}
		seg := jpg[i+4 : i+2+size]
		if marker == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			t := seg[6:]
			var bo binary.ByteOrder
			switch string(t[:2]) {
			case "II":
				bo = binary.LittleEndian
			case "MM":
				bo = binary.BigEndian
			default:
				return 0
			}
			ifd := int(bo.Uint32(t[4:]))
			if ifd < 8 || ifd+2 > len(t) {
				return 0
			}
			n := int(bo.Uint16(t[ifd:]))
			for e := ifd + 2; e+12 <= len(t) && n > 0; e, n = e+12, n-1 {
				if bo.Uint16(t[e:]) == 0x0112 && bo.Uint16(t[e+2:]) == 3 {
					if o := int(bo.Uint16(t[e+8:])); o >= 1 && o <= 8 {
						return o
					}
					return 0
				}
			}
			return 0
		}
		i += 2 + size
	}
	return 0
}

func orientRGBA(src *image.RGBA, o int) *image.RGBA {
	if src == nil || o <= 1 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			default:
				sx, sy = x, y
			}
			soff := sy*src.Stride + sx*4
			doff := y*dst.Stride + x*4
			copy(dst.Pix[doff:doff+4], src.Pix[soff:soff+4])
		}
	}
	return dst
}

func rotateRGBA90CW(src *image.RGBA, times int) *image.RGBA {
	if src == nil {
		return nil
	}
	steps := ((times % 4) + 4) % 4
	if steps == 0 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	var dw, dh int
	if steps%2 == 1 {
		dw, dh = h, w
	} else {
		dw, dh = w, h
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			var sx, sy int
			switch steps {
			case 1: // 90 deg CW: (sx, sy) -> (h-1-sy, sx)
				sx, sy = y, h-1-x
			case 2: // 180 deg
				sx, sy = w-1-x, h-1-y
			case 3: // 270 deg CW
				sx, sy = w-1-y, x
			}
			soff := sy*src.Stride + sx*4
			doff := y*dst.Stride + x*4
			copy(dst.Pix[doff:doff+4], src.Pix[soff:soff+4])
		}
	}
	return dst
}

func decodeImageEditorRGBA(data []byte, ext string) (*image.RGBA, error) {
	if len(data) == 0 {
		return nil, errors.New("empty image data")
	}
	if strings.EqualFold(strings.TrimSpace(ext), ".svg") {
		svg, err := ui.ParseSVG(data)
		if err != nil {
			return nil, err
		}
		w, h := ui.ImageSize(svg)
		iw, ih := max(1, int(math.Round(float64(w)))), max(1, int(math.Round(float64(h))))
		if iw < 256 && ih < 256 {
			scale := 512.0 / float64(max(iw, ih))
			iw = max(1, int(math.Round(float64(iw)*scale)))
			ih = max(1, int(math.Round(float64(ih)*scale)))
		}
		if iw > imageEditorMaxSide || ih > imageEditorMaxSide {
			scale := float64(imageEditorMaxSide) / float64(max(iw, ih))
			iw = max(1, int(math.Round(float64(iw)*scale)))
			ih = max(1, int(math.Round(float64(ih)*scale)))
		}
		rendered := ui.Render(func(c *ui.Context) {
			ui.Image(c, svg).Size(float32(iw), float32(ih)).Fit(ui.FillBox)
		}, iw, ih, 1)
		return rendered, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	rgba := imageEditorToRGBA(img)
	if rgba == nil {
		return nil, errors.New("empty decoded image")
	}
	if o := imageEditorEXIFOrientation(data); o > 1 {
		rgba = orientRGBA(rgba, o)
	}
	rgba = downscaleRGBA(rgba, imageEditorMaxSide)
	return rgba, nil
}

func buildMosaicGrid(img *image.RGBA) imageEditorMosaicGrid {
	if img == nil {
		return imageEditorMosaicGrid{}
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return imageEditorMosaicGrid{}
	}
	cell := max(8, min(32, min(w, h)/36))
	cols := (w + cell - 1) / cell
	rows := (h + cell - 1) / cell
	colors := make([]ui.Color, cols*rows)
	for gy := range rows {
		y0 := gy * cell
		y1 := min(h, y0+cell)
		for gx := range cols {
			x0 := gx * cell
			x1 := min(w, x0+cell)
			var sr, sg, sb, sa int
			for sy := y0; sy < y1; sy++ {
				row := img.Pix[sy*img.Stride:]
				for sx := x0; sx < x1; sx++ {
					off := sx * 4
					sr += int(row[off])
					sg += int(row[off+1])
					sb += int(row[off+2])
					sa += int(row[off+3])
				}
			}
			n := max(1, (x1-x0)*(y1-y0))
			r := uint8((sr + n/2) / n)
			g := uint8((sg + n/2) / n)
			b := uint8((sb + n/2) / n)
			a := float32((sa+n/2)/n) / 255.0
			colors[gy*cols+gx] = ui.RGBA(r, g, b, a)
		}
	}
	return imageEditorMosaicGrid{
		cellSize: cell,
		cols:     cols,
		rows:     rows,
		imgW:     w,
		imgH:     h,
		colors:   colors,
	}
}

func addMosaicCellsForSegment(grid imageEditorMosaicGrid, a, b [2]float32, radiusNorm float32, seen map[imageEditorCell]struct{}, out *[]imageEditorCell) {
	if grid.cols <= 0 || grid.rows <= 0 || grid.imgW <= 0 || grid.imgH <= 0 {
		return
	}
	ref := float32(min(grid.imgW, grid.imgH))
	radPx := max(float32(grid.cellSize)*0.65, radiusNorm*ref)
	ax, ay := a[0]*float32(grid.imgW), a[1]*float32(grid.imgH)
	bx, by := b[0]*float32(grid.imgW), b[1]*float32(grid.imgH)

	minX := min(ax, bx) - radPx
	maxX := max(ax, bx) + radPx
	minY := min(ay, by) - radPx
	maxY := max(ay, by) + radPx

	gx0 := max(0, int(math.Floor(float64(minX)/float64(grid.cellSize))))
	gx1 := min(grid.cols-1, int(math.Floor(float64(maxX)/float64(grid.cellSize))))
	gy0 := max(0, int(math.Floor(float64(minY)/float64(grid.cellSize))))
	gy1 := min(grid.rows-1, int(math.Floor(float64(maxY)/float64(grid.cellSize))))

	dx, dy := bx-ax, by-ay
	segLenSq := dx*dx + dy*dy
	radSq := radPx * radPx

	for gy := gy0; gy <= gy1; gy++ {
		cy := (float32(gy) + 0.5) * float32(grid.cellSize)
		for gx := gx0; gx <= gx1; gx++ {
			cx := (float32(gx) + 0.5) * float32(grid.cellSize)
			var t float32
			if segLenSq > 0.0001 {
				t = ((cx-ax)*dx + (cy-ay)*dy) / segLenSq
				t = imgEditorClamp01(t)
			}
			px := ax + t*dx
			py := ay + t*dy
			ddx, ddy := cx-px, cy-py
			if ddx*ddx+ddy*ddy <= radSq {
				cell := imageEditorCell{GX: gx, GY: gy}
				if _, ok := seen[cell]; !ok {
					seen[cell] = struct{}{}
					*out = append(*out, cell)
				}
			}
		}
	}
}

func collectMosaicCells(grid imageEditorMosaicGrid, points [][2]float32, radiusNorm float32) []imageEditorCell {
	if len(points) == 0 || grid.cols <= 0 || grid.rows <= 0 {
		return nil
	}
	seen := make(map[imageEditorCell]struct{}, len(points)*4)
	var cells []imageEditorCell
	if len(points) == 1 {
		addMosaicCellsForSegment(grid, points[0], points[0], radiusNorm, seen, &cells)
		return cells
	}
	for i := 1; i < len(points); i++ {
		addMosaicCellsForSegment(grid, points[i-1], points[i], radiusNorm, seen, &cells)
	}
	return cells
}

func sampleBrushPolyline(points [][2]float32, imgRect ui.Rect) [][2]float32 {
	if len(points) < 2 {
		return nil
	}
	toX := func(nx float32) float32 { return imgRect.X + nx*imgRect.W }
	toY := func(ny float32) float32 { return imgRect.Y + ny*imgRect.H }

	if len(points) == 2 {
		return [][2]float32{
			{toX(points[0][0]), toY(points[0][1])},
			{toX(points[1][0]), toY(points[1][1])},
		}
	}

	out := make([][2]float32, 0, len(points)*4)
	p0 := [2]float32{toX(points[0][0]), toY(points[0][1])}
	out = append(out, p0)
	cur := p0
	const steps = 4
	for i := 1; i < len(points)-1; i++ {
		ctrl := [2]float32{toX(points[i][0]), toY(points[i][1])}
		nxt := [2]float32{toX(points[i+1][0]), toY(points[i+1][1])}
		mid := [2]float32{(ctrl[0] + nxt[0]) * 0.5, (ctrl[1] + nxt[1]) * 0.5}
		for s := 1; s <= steps; s++ {
			t := float32(s) / float32(steps)
			u := 1 - t
			px := u*u*cur[0] + 2*u*t*ctrl[0] + t*t*mid[0]
			py := u*u*cur[1] + 2*u*t*ctrl[1] + t*t*mid[1]
			out = append(out, [2]float32{px, py})
		}
		cur = mid
	}
	last := [2]float32{toX(points[len(points)-1][0]), toY(points[len(points)-1][1])}
	out = append(out, last)
	return out
}

func paintImageEditorAnnotation(p *ui.Painter, imgRect ui.Rect, mosaic imageEditorMosaicGrid, ann imageEditorAnnotation, selected bool) {
	refDim := min(imgRect.W, imgRect.H)
	col := imageEditorColorAt(ann.colorIdx)
	strokeW := imageEditorStrokeWidth(ann.sizeIdx, refDim)

	toX := func(nx float32) float32 { return imgRect.X + nx*imgRect.W }
	toY := func(ny float32) float32 { return imgRect.Y + ny*imgRect.H }

	switch ann.kind {
	case imgToolMosaic:
		if mosaic.cols <= 0 || mosaic.rows <= 0 || mosaic.imgW <= 0 || mosaic.imgH <= 0 {
			return
		}
		sx := imgRect.W / float32(mosaic.imgW)
		sy := imgRect.H / float32(mosaic.imgH)
		for _, cell := range ann.mosaicCells {
			if cell.GX < 0 || cell.GX >= mosaic.cols || cell.GY < 0 || cell.GY >= mosaic.rows {
				continue
			}
			x0 := float32(cell.GX * mosaic.cellSize)
			y0 := float32(cell.GY * mosaic.cellSize)
			x1 := float32(min(mosaic.imgW, (cell.GX+1)*mosaic.cellSize))
			y1 := float32(min(mosaic.imgH, (cell.GY+1)*mosaic.cellSize))
			r := ui.Rect{
				X: imgRect.X + x0*sx,
				Y: imgRect.Y + y0*sy,
				W: (x1 - x0) * sx,
				H: (y1 - y0) * sy,
			}
			// Slight overlap prevents hairline seams at fractional scale factors.
			r.W += 0.5
			r.H += 0.5
			p.Fill(r, mosaic.colors[cell.GY*mosaic.cols+cell.GX], 0)
		}

	case imgToolBrush:
		if len(ann.points) == 0 {
			return
		}
		if len(ann.points) == 1 {
			cx, cy := toX(ann.points[0][0]), toY(ann.points[0][1])
			r := strokeW * 0.5
			p.Fill(ui.Rect{X: cx - r, Y: cy - r, W: strokeW, H: strokeW}, col, r)
			return
		}
		sampled := sampleBrushPolyline(ann.points, imgRect)
		if len(sampled) >= 2 {
			p.StrokePolyline(sampled, strokeW, col)
		}

	case imgToolRect:
		x0, y0 := toX(ann.start[0]), toY(ann.start[1])
		x1, y1 := toX(ann.end[0]), toY(ann.end[1])
		rx := min(x0, x1)
		ry := min(y0, y1)
		rw := max(x0, x1) - rx
		rh := max(y0, y1) - ry
		if rw < 1 && rh < 1 {
			return
		}
		rad := min(strokeW*1.2, min(rw, rh)*0.2)
		p.Stroke(ui.Rect{X: rx, Y: ry, W: rw, H: rh}, col, rad, strokeW)

	case imgToolArrow:
		x0, y0 := toX(ann.start[0]), toY(ann.start[1])
		x1, y1 := toX(ann.end[0]), toY(ann.end[1])
		dx, dy := x1-x0, y1-y0
		dist := float32(math.Hypot(float64(dx), float64(dy)))
		if dist < 2 {
			return
		}
		ux, uy := dx/dist, dy/dist
		px, py := -uy, ux
		headLen := min(dist*0.48, max(strokeW*4.2, 12))
		headHalfW := headLen * 0.44
		notchDist := headLen * 0.72
		shaftEndX := x1 - ux*notchDist
		shaftEndY := y1 - uy*notchDist

		p.StrokePolyline([][2]float32{{x0, y0}, {shaftEndX, shaftEndY}}, strokeW, col)

		leftX := x1 - ux*headLen + px*headHalfW
		leftY := y1 - uy*headLen + py*headHalfW
		rightX := x1 - ux*headLen - px*headHalfW
		rightY := y1 - uy*headLen - py*headHalfW
		notchX := x1 - ux*(headLen*0.76)
		notchY := y1 - uy*(headLen*0.76)

		var head ui.Path
		head.MoveTo(x1, y1).
			LineTo(leftX, leftY).
			LineTo(notchX, notchY).
			LineTo(rightX, rightY).
			Close()
		p.FillPath(&head, col)

	case imgToolStep:
		num := ann.stepNum
		if num <= 0 {
			num = 1
		}
		r := imageEditorStepRadius(ann.sizeIdx, refDim)
		cx := max(imgRect.X+r+2, min(imgRect.X+imgRect.W-r-2, toX(ann.start[0])))
		cy := max(imgRect.Y+r+2, min(imgRect.Y+imgRect.H-r-2, toY(ann.start[1])))
		circleRect := ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}
		p.Shadow(circleRect, r, 0, 2, 7, 0, ui.RGBA(0, 0, 0, 0.42))
		p.Fill(circleRect, col, r)
		rimCol := ui.RGBA(255, 255, 255, 0.94)
		if col == imageEditorPalette[5] { // White badge gets dark contrast rim
			rimCol = ui.RGBA(28, 28, 30, 0.72)
		}
		p.Stroke(circleRect, rimCol, r, max(float32(1.5), r*0.11))

		numText := strconv.Itoa(num)
		fontSize := r * 1.12
		if len(numText) >= 2 {
			fontSize = r * 0.90
		}
		ink := imageEditorTextInkForFill(col)
		span := ui.Span{Text: numText, Size: fontSize, Weight: 700, Color: ink}
		tw, th := p.MeasureText(0, span)
		p.RichText(cx-tw*0.5, cy-th*0.5, 0, span)

		if selected {
			selR := r + 4
			p.StrokeDashed(ui.Rect{X: cx - selR, Y: cy - selR, W: selR * 2, H: selR * 2}, ui.RGBA(255, 255, 255, 0.94), selR, 1.25)
		}

	case imgToolCallout:
		displayText := strings.TrimSpace(ann.text)
		ghost := false
		if displayText == "" {
			displayText = "…"
			ghost = true
		}
		fontSize := imageEditorTextFontSize(ann.sizeIdx, refDim)
		maxW := max(64, imgRect.W*0.58)
		span := ui.Span{Text: displayText, Size: fontSize, Weight: 600, Color: imageEditorTextInkForFill(col)}
		tw, th := p.MeasureText(maxW, span)
		padX := max(float32(8), fontSize*0.46)
		padY := max(float32(5), fontSize*0.26)
		boxW := max(fontSize*1.8, tw+padX*2)
		boxH := th + padY*2

		bx := toX(ann.end[0]) - boxW*0.5
		by := toY(ann.end[1]) - boxH*0.5
		bx = max(imgRect.X+4, min(imgRect.X+imgRect.W-boxW-4, bx))
		by = max(imgRect.Y+4, min(imgRect.Y+imgRect.H-boxH-4, by))
		box := ui.Rect{X: bx, Y: by, W: boxW, H: boxH}
		rad := max(float32(7), fontSize*0.36)

		tx, ty := toX(ann.start[0]), toY(ann.start[1])
		bcx, bcy := bx+boxW*0.5, by+boxH*0.5
		dx, dy := tx-bcx, ty-bcy
		dist := float32(math.Hypot(float64(dx), float64(dy)))
		tipOutside := tx < bx || tx > bx+boxW || ty < by || ty > by+boxH

		fillCol := col
		if ghost {
			fillCol = col.Alpha(0.75)
		}
		rimCol := ui.RGBA(255, 255, 255, 0.88)
		if col == imageEditorPalette[5] {
			rimCol = ui.RGBA(28, 28, 30, 0.55)
		}

		// Seamless triangular speech-bubble pointer tail aiming at ann.start.
		if tipOutside && dist >= 4 {
			ux, uy := dx/dist, dy/dist
			px, py := -uy, ux
			baseHalfW := min(max(float32(5.5), fontSize*0.34), min(boxW, boxH)*0.28)
			anchorOffset := min(dist*0.20, min(boxW, boxH)*0.22)
			ax := bcx + ux*anchorOffset
			ay := bcy + uy*anchorOffset
			var tail ui.Path
			tail.MoveTo(tx, ty).
				LineTo(ax+px*baseHalfW, ay+py*baseHalfW).
				LineTo(ax-px*baseHalfW, ay-py*baseHalfW).
				Close()
			p.FillPath(&tail, fillCol)

			// Crisp target dot at tip so the exact pointed element is unmistakable.
			dotR := max(float32(3.2), fontSize*0.16)
			dotRect := ui.Rect{X: tx - dotR, Y: ty - dotR, W: dotR * 2, H: dotR * 2}
			p.Fill(dotRect, fillCol, dotR)
			p.Stroke(dotRect, rimCol, dotR, 1.25)
		}

		p.Shadow(box, rad, 0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.36))
		p.Fill(box, fillCol, rad)
		p.Stroke(box, rimCol, rad, 1.25)
		p.RichText(bx+padX, by+padY, maxW, span)

		if selected {
			selBox := ui.Rect{X: bx - 3, Y: by - 3, W: boxW + 6, H: boxH + 6}
			p.StrokeDashed(selBox, ui.RGBA(255, 255, 255, 0.94), rad+2, 1.25)
			// Draggable pointer tip handle.
			hr := float32(6)
			hRect := ui.Rect{X: tx - hr, Y: ty - hr, W: hr * 2, H: hr * 2}
			p.Fill(hRect, ui.RGB(255, 255, 255), hr)
			p.Stroke(hRect, col, hr, 2)
		}

	case imgToolText:
		if strings.TrimSpace(ann.text) == "" {
			return
		}
		fontSize := imageEditorTextFontSize(ann.sizeIdx, refDim)
		maxW := max(48, imgRect.W*0.86)
		span := ui.Span{Text: ann.text, Size: fontSize, Weight: 600, Color: col}
		tw, th := p.MeasureText(maxW, span)
		padX := max(float32(6), fontSize*0.36)
		padY := max(float32(3), fontSize*0.18)
		boxW := tw + padX*2
		boxH := th + padY*2

		// Clamp label inside image bounds so annotations near edges stay legible.
		bx := toX(ann.start[0]) - boxW*0.5
		by := toY(ann.start[1]) - boxH*0.5
		bx = max(imgRect.X+2, min(imgRect.X+imgRect.W-boxW-2, bx))
		by = max(imgRect.Y+2, min(imgRect.Y+imgRect.H-boxH-2, by))
		box := ui.Rect{X: bx, Y: by, W: boxW, H: boxH}

		if ann.textFillBg {
			rad := max(float32(5), fontSize*0.28)
			p.Fill(box, col, rad)
			ink := imageEditorTextInkForFill(col)
			p.RichText(bx+padX, by+padY, maxW, ui.Span{Text: ann.text, Size: fontSize, Weight: 600, Color: ink})
		} else {
			shadowCol := ui.RGBA(0, 0, 0, 0.72)
			if col == imageEditorPalette[6] { // Dark ink gets subtle light halo
				shadowCol = ui.RGBA(255, 255, 255, 0.72)
			}
			off := max(float32(1), fontSize*0.06)
			p.RichText(bx+padX+off, by+padY+off, maxW, ui.Span{Text: ann.text, Size: fontSize, Weight: 600, Color: shadowCol})
			p.RichText(bx+padX, by+padY, maxW, span)
		}
		if selected {
			selBox := ui.Rect{X: bx - 3, Y: by - 3, W: boxW + 6, H: boxH + 6}
			p.StrokeDashed(selBox, ui.RGBA(255, 255, 255, 0.92), 6, 1.25)
		}
	}
}

func paintImageEditorScene(
	p *ui.Painter, imgRect ui.Rect, bmp *ui.Bitmap,
	mosaic imageEditorMosaicGrid,
	annotations []imageEditorAnnotation,
	activeAnn *imageEditorAnnotation,
	selectedTextIdx int,
	showSelection bool,
) {
	if bmp == nil || imgRect.W <= 0 || imgRect.H <= 0 {
		return
	}
	p.Clip(imgRect, 0, func() {
		p.Image(bmp, imgRect, ui.FillBox)
		for i, ann := range annotations {
			sel := showSelection && i == selectedTextIdx && isSelectableAnnotationKind(ann.kind)
			paintImageEditorAnnotation(p, imgRect, mosaic, ann, sel)
		}
		if activeAnn != nil {
			paintImageEditorAnnotation(p, imgRect, mosaic, *activeAnn, false)
		}
	})
}

func exportImageEditorPNG(
	workingRGBA *image.RGBA,
	workingBmp *ui.Bitmap,
	mosaic imageEditorMosaicGrid,
	crop imageEditorNormRect,
	annotations []imageEditorAnnotation,
) ([]byte, *ui.Bitmap, int, int, error) {
	if workingRGBA == nil {
		return nil, nil, 0, 0, errors.New("no working image")
	}
	fullW, fullH := workingRGBA.Bounds().Dx(), workingRGBA.Bounds().Dy()
	if fullW <= 0 || fullH <= 0 {
		return nil, nil, 0, 0, errors.New("invalid working image dimensions")
	}
	cropPx := crop.pixelBounds(fullW, fullH)
	outW, outH := cropPx.Dx(), cropPx.Dy()
	if outW <= 0 || outH <= 0 {
		return nil, nil, 0, 0, errors.New("invalid crop dimensions")
	}
	if workingBmp == nil {
		workingBmp = ui.NewBitmap(workingRGBA)
	}
	annCopy := cloneImageEditorAnnotations(annotations)
	rendered := ui.Render(func(c *ui.Context) {
		ui.Box(c).Size(float32(outW), float32(outH)).Draw(func(p *ui.Painter, r ui.Rect) {
			imgRect := ui.Rect{
				X: r.X - float32(cropPx.Min.X),
				Y: r.Y - float32(cropPx.Min.Y),
				W: float32(fullW),
				H: float32(fullH),
			}
			paintImageEditorScene(p, imgRect, workingBmp, mosaic, annCopy, nil, -1, false)
		})
	}, outW, outH, 1)
	if rendered == nil {
		return nil, nil, 0, 0, errors.New("failed to render edited image")
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := enc.Encode(&buf, rendered); err != nil {
		return nil, nil, 0, 0, err
	}
	previewBmp := ui.NewBitmap(rendered)
	return buf.Bytes(), previewBmp, outW, outH, nil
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
		if a.shouldUseRemoteFS(sid) {
			if rc := a.serverClientFor(sid); rc != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				data, _, truncated, err := readRemoteFileBytes(ctx, rc, m.Path, filePreviewMaxImageSize)
				cancel()
				if err == nil && !truncated && len(data) > 0 {
					return data, filepath.Ext(m.Path), nil
				}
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

func (a *app) openImageEditorForComposer(blockID string, mediaIdx int, m agentsvc.MediaInput, label string) {
	if a == nil || blockID == "" {
		return
	}
	if a.agent.imagePreview.open {
		a.closeImagePreview()
	}
	if a.agent.imageEditor.open {
		a.closeImageEditor()
	}
	serverID := a.blockWorkspaceServerIDByID(blockID)
	target := agentImageEditTarget{
		blockID:  blockID,
		mediaIdx: mediaIdx,
		serverID: serverID,
		media:    m,
	}
	a.agent.imageEditor = agentImageEditor{
		open:            true,
		loading:         true,
		target:          target,
		label:           label,
		crop:            fullNormRect(),
		tool:            imgToolBrush,
		colorIdx:        0,
		sizeIdx:         1,
		selectedTextIdx: -1,
		editingTextIdx:  -1,
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.agent.imageEditor.cancelLoad = cancel

	publish := func(rgba *image.RGBA, err error) {
		if ctx.Err() != nil {
			return
		}
		st := &a.agent.imageEditor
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

	load := func() (*image.RGBA, error) {
		data, ext, err := a.readImageEditorSourceBytes(serverID, m)
		if err != nil {
			return nil, err
		}
		return decodeImageEditorRGBA(data, ext)
	}

	if !a.runtimeReady {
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
	if a.agent.imagePreview.open {
		a.closeImagePreview()
	}
	if a.agent.imageEditor.open {
		a.closeImageEditor()
	}
	ext := filepath.Ext(att.Name)
	label := att.Name
	inSettings := a.feedback.openInSettings

	a.agent.imageEditor = agentImageEditor{
		open:             true,
		inSettingsWindow: inSettings,
		loading:          true,
		target:           agentImageEditTarget{feedbackAttID: att.ID},
		label:            label,
		crop:             fullNormRect(),
		tool:             imgToolBrush,
		colorIdx:         0,
		sizeIdx:          1,
		selectedTextIdx:  -1,
		editingTextIdx:   -1,
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.agent.imageEditor.cancelLoad = cancel

	publish := func(rgba *image.RGBA, err error) {
		if ctx.Err() != nil {
			return
		}
		st := &a.agent.imageEditor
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

	if !a.runtimeReady {
		rgba, err := decodeImageEditorRGBA(dataCopy, ext)
		publish(rgba, err)
		return
	}

	a.invalidateAllWindows()
	go func() {
		rgba, err := decodeImageEditorRGBA(dataCopy, ext)
		mygo.RunOnMain(func() { publish(rgba, err) })
	}()
}

func (a *app) closeImageEditor() {
	st := &a.agent.imageEditor
	if st.cancelLoad != nil {
		st.cancelLoad()
	}
	if st.cancelSave != nil {
		st.cancelSave()
	}
	a.agent.imageEditor = agentImageEditor{
		selectedTextIdx: -1,
		editingTextIdx:  -1,
	}
	a.invalidateAllWindows()
}

func (a *app) saveImageEditor() {
	st := &a.agent.imageEditor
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
		st := &a.agent.imageEditor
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

	if !a.runtimeReady {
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
	if a.agent.imageEditorOriginals == nil {
		a.agent.imageEditorOriginals = make(map[string]agentsvc.MediaInput)
	}
	orig := prev
	if prev.Path != "" {
		if rootOrig, ok := a.agent.imageEditorOriginals[prev.Path]; ok {
			orig = rootOrig
		}
	}
	a.agent.imageEditorOriginals[savedPath] = orig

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
		if a.agent.imageThumbCache == nil {
			a.agent.imageThumbCache = make(map[string]*agentThumbEntry)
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
		cacheKey := savedPath
		sid := normalizeServerID(target.serverID)
		if a.shouldUseRemoteFS(sid) {
			cacheKey = qualifyServerEntityID(sid, savedPath)
		}
		a.agent.imageThumbCache[cacheKey] = entry
		a.agent.imageThumbCache[savedPath] = entry
	}

	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (st *agentImageEditor) applyCropAspect(aspect imageEditorCropAspect) {
	st.cropAspect = aspect
	if aspect == imgCropFree || st.workingRGBA == nil {
		return
	}
	iw := float32(st.workingRGBA.Bounds().Dx())
	ih := float32(st.workingRGBA.Bounds().Dy())
	if iw <= 0 || ih <= 0 {
		return
	}
	var targetRatio float32
	switch aspect {
	case imgCrop1x1:
		targetRatio = 1
	case imgCrop4x3:
		targetRatio = 4.0 / 3.0
	case imgCrop16x9:
		targetRatio = 16.0 / 9.0
	default:
		return
	}
	st.pushUndo()
	curW := st.crop.W * iw
	curH := st.crop.H * ih
	cx := (st.crop.X + st.crop.W*0.5) * iw
	cy := (st.crop.Y + st.crop.H*0.5) * ih

	newW := curW
	newH := curW / targetRatio
	if newH > curH {
		newH = curH
		newW = curH * targetRatio
	}
	if newW > iw {
		newW = iw
		newH = newW / targetRatio
	}
	if newH > ih {
		newH = ih
		newW = newH * targetRatio
	}
	nw := imgEditorClamp01(newW / iw)
	nh := imgEditorClamp01(newH / ih)
	nx := imgEditorClamp01(cx/iw - nw*0.5)
	ny := imgEditorClamp01(cy/ih - nh*0.5)
	if nx+nw > 1 {
		nx = 1 - nw
	}
	if ny+nh > 1 {
		ny = 1 - nh
	}
	st.crop = imageEditorNormRect{X: max(0, nx), Y: max(0, ny), W: nw, H: nh}
}

func imageEditorCropAspectRatio(aspect imageEditorCropAspect) float32 {
	switch aspect {
	case imgCrop1x1:
		return 1
	case imgCrop4x3:
		return 4.0 / 3.0
	case imgCrop16x9:
		return 16.0 / 9.0
	default:
		return 0
	}
}

func hitTestCropHandle(x, y float32, cropRect ui.Rect, touch bool) imageEditorCropHandle {
	hr := float32(14)
	if touch {
		hr = 24
	}
	near := func(ax, ay float32) bool {
		return math.Abs(float64(x-ax)) <= float64(hr) && math.Abs(float64(y-ay)) <= float64(hr)
	}
	x0, y0 := cropRect.X, cropRect.Y
	x1, y1 := cropRect.X+cropRect.W, cropRect.Y+cropRect.H
	xm, ym := (x0+x1)*0.5, (y0+y1)*0.5

	switch {
	case near(x0, y0):
		return imgCropHandleTL
	case near(x1, y0):
		return imgCropHandleTR
	case near(x0, y1):
		return imgCropHandleBL
	case near(x1, y1):
		return imgCropHandleBR
	case near(xm, y0):
		return imgCropHandleT
	case near(xm, y1):
		return imgCropHandleB
	case near(x0, ym):
		return imgCropHandleL
	case near(x1, ym):
		return imgCropHandleR
	case x >= x0 && x <= x1 && y >= y0 && y <= y1:
		return imgCropHandleMove
	default:
		return imgCropHandleNone
	}
}

func updateCropFromDrag(
	orig imageEditorNormRect,
	handle imageEditorCropHandle,
	start, cur [2]float32,
	imgW, imgH float32,
	aspect imageEditorCropAspect,
) imageEditorNormRect {
	dx := cur[0] - start[0]
	dy := cur[1] - start[1]
	minW := max(float32(0.05), min(float32(0.25), 24/max(1, imgW)))
	minH := max(float32(0.05), min(float32(0.25), 24/max(1, imgH)))

	if handle == imgCropHandleMove {
		nx := max(0, min(1-orig.W, orig.X+dx))
		ny := max(0, min(1-orig.H, orig.Y+dy))
		return imageEditorNormRect{X: nx, Y: ny, W: orig.W, H: orig.H}
	}

	left := orig.X
	top := orig.Y
	right := orig.X + orig.W
	bottom := orig.Y + orig.H

	switch handle {
	case imgCropHandleTL:
		left = imgEditorClamp01(min(right-minW, orig.X+dx))
		top = imgEditorClamp01(min(bottom-minH, orig.Y+dy))
	case imgCropHandleTR:
		right = imgEditorClamp01(max(left+minW, orig.X+orig.W+dx))
		top = imgEditorClamp01(min(bottom-minH, orig.Y+dy))
	case imgCropHandleBL:
		left = imgEditorClamp01(min(right-minW, orig.X+dx))
		bottom = imgEditorClamp01(max(top+minH, orig.Y+orig.H+dy))
	case imgCropHandleBR:
		right = imgEditorClamp01(max(left+minW, orig.X+orig.W+dx))
		bottom = imgEditorClamp01(max(top+minH, orig.Y+orig.H+dy))
	case imgCropHandleT:
		top = imgEditorClamp01(min(bottom-minH, orig.Y+dy))
	case imgCropHandleB:
		bottom = imgEditorClamp01(max(top+minH, orig.Y+orig.H+dy))
	case imgCropHandleL:
		left = imgEditorClamp01(min(right-minW, orig.X+dx))
	case imgCropHandleR:
		right = imgEditorClamp01(max(left+minW, orig.X+orig.W+dx))
	}

	r := imageEditorNormRect{X: left, Y: top, W: right - left, H: bottom - top}
	if ratio := imageEditorCropAspectRatio(aspect); ratio > 0 && imgW > 0 && imgH > 0 {
		// Keep requested aspect ratio in pixel coordinates.
		normRatio := ratio * (imgH / imgW) // want r.W / r.H == normRatio
		switch handle {
		case imgCropHandleT, imgCropHandleB:
			w := r.H * normRatio
			cx := orig.X + orig.W*0.5
			if w > 1 {
				w = 1
				r.H = w / normRatio
			}
			r.W = max(minW, w)
			r.X = max(0, min(1-r.W, cx-r.W*0.5))
			if handle == imgCropHandleT {
				r.Y = bottom - r.H
			}
		default:
			h := r.W / normRatio
			if handle == imgCropHandleTL || handle == imgCropHandleTR {
				if bottom-h < 0 {
					h = bottom
					r.W = h * normRatio
					if handle == imgCropHandleTL {
						r.X = right - r.W
					}
				}
				r.H = max(minH, h)
				r.Y = bottom - r.H
			} else {
				if top+h > 1 {
					h = 1 - top
					r.W = h * normRatio
					if handle == imgCropHandleBL {
						r.X = right - r.W
					}
				}
				r.H = max(minH, h)
			}
		}
	}
	r.X = imgEditorClamp01(r.X)
	r.Y = imgEditorClamp01(r.Y)
	r.W = max(minW, min(1-r.X, r.W))
	r.H = max(minH, min(1-r.Y, r.H))
	return r
}

func paintCropOverlay(p *ui.Painter, imgRect ui.Rect, crop imageEditorNormRect, activeCropTool, touch bool) {
	cr := ui.Rect{
		X: imgRect.X + crop.X*imgRect.W,
		Y: imgRect.Y + crop.Y*imgRect.H,
		W: crop.W * imgRect.W,
		H: crop.H * imgRect.H,
	}
	scrimAlpha := float32(0.58)
	if !activeCropTool {
		if crop.isFull() {
			return
		}
		scrimAlpha = 0.72
	}
	scrim := ui.RGBA(0, 0, 0, scrimAlpha)
	// Four dimming bands outside the crop rectangle.
	if cr.Y > imgRect.Y {
		p.Fill(ui.Rect{X: imgRect.X, Y: imgRect.Y, W: imgRect.W, H: cr.Y - imgRect.Y}, scrim, 0)
	}
	botY := cr.Y + cr.H
	imgBot := imgRect.Y + imgRect.H
	if botY < imgBot {
		p.Fill(ui.Rect{X: imgRect.X, Y: botY, W: imgRect.W, H: imgBot - botY}, scrim, 0)
	}
	if cr.X > imgRect.X {
		p.Fill(ui.Rect{X: imgRect.X, Y: cr.Y, W: cr.X - imgRect.X, H: cr.H}, scrim, 0)
	}
	rightX := cr.X + cr.W
	imgRight := imgRect.X + imgRect.W
	if rightX < imgRight {
		p.Fill(ui.Rect{X: rightX, Y: cr.Y, W: imgRight - rightX, H: cr.H}, scrim, 0)
	}

	if !activeCropTool {
		p.Stroke(cr, ui.RGBA(255, 255, 255, 0.50), 0, 1)
		return
	}

	// Rule-of-thirds grid lines inside the crop frame.
	gridCol := ui.RGBA(255, 255, 255, 0.34)
	for i := 1; i <= 2; i++ {
		gx := cr.X + cr.W*float32(i)/3
		gy := cr.Y + cr.H*float32(i)/3
		p.Fill(ui.Rect{X: gx - 0.5, Y: cr.Y, W: 1, H: cr.H}, gridCol, 0)
		p.Fill(ui.Rect{X: cr.X, Y: gy - 0.5, W: cr.W, H: 1}, gridCol, 0)
	}

	// Crisp white border.
	white := ui.RGBA(255, 255, 255, 0.96)
	p.Stroke(cr, white, 0, 1.5)

	// Corner L-brackets and edge midpoint bars (slightly bolder on touch screens).
	armCap := float32(18)
	thick := float32(3.2)
	if touch {
		armCap = 22
		thick = 3.8
	}
	arm := min(armCap, min(cr.W, cr.H)*0.28)
	x0, y0 := cr.X, cr.Y
	x1, y1 := cr.X+cr.W, cr.Y+cr.H
	// TL
	p.Fill(ui.Rect{X: x0 - 1, Y: y0 - 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x0 - 1, Y: y0 - 1, W: thick, H: arm}, white, 1)
	// TR
	p.Fill(ui.Rect{X: x1 - arm + 1, Y: y0 - 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x1 - thick + 1, Y: y0 - 1, W: thick, H: arm}, white, 1)
	// BL
	p.Fill(ui.Rect{X: x0 - 1, Y: y1 - thick + 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x0 - 1, Y: y1 - arm + 1, W: thick, H: arm}, white, 1)
	// BR
	p.Fill(ui.Rect{X: x1 - arm + 1, Y: y1 - thick + 1, W: arm, H: thick}, white, 1)
	p.Fill(ui.Rect{X: x1 - thick + 1, Y: y1 - arm + 1, W: thick, H: arm}, white, 1)
	// Edge midpoints
	midLen := min(float32(22), min(cr.W, cr.H)*0.22)
	if midLen >= 8 {
		xm, ym := (x0+x1)*0.5, (y0+y1)*0.5
		p.Fill(ui.Rect{X: xm - midLen*0.5, Y: y0 - 1, W: midLen, H: thick}, white, 1)
		p.Fill(ui.Rect{X: xm - midLen*0.5, Y: y1 - thick + 1, W: midLen, H: thick}, white, 1)
		p.Fill(ui.Rect{X: x0 - 1, Y: ym - midLen*0.5, W: thick, H: midLen}, white, 1)
		p.Fill(ui.Rect{X: x1 - thick + 1, Y: ym - midLen*0.5, W: thick, H: midLen}, white, 1)
	}
}

func (st *agentImageEditor) hitTestStepAnnotation(x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	pad := float32(6)
	if touch {
		pad = 14
	}
	for i := len(st.annotations) - 1; i >= 0; i-- {
		ann := st.annotations[i]
		if ann.kind != imgToolStep {
			continue
		}
		r := imageEditorStepRadius(ann.sizeIdx, refDim)
		cx := max(imgRect.X+r+2, min(imgRect.X+imgRect.W-r-2, imgRect.X+ann.start[0]*imgRect.W))
		cy := max(imgRect.Y+r+2, min(imgRect.Y+imgRect.H-r-2, imgRect.Y+ann.start[1]*imgRect.H))
		hitR := r + pad
		dx, dy := x-cx, y-cy
		if dx*dx+dy*dy <= hitR*hitR {
			return i
		}
	}
	return -1
}

func (st *agentImageEditor) hitTestCalloutTip(x, y float32, imgRect ui.Rect, touch bool) int {
	rad := float64(14)
	if touch {
		rad = 22
	}
	// Prefer currently selected callout's tip handle first.
	if idx := st.selectedTextIdx; idx >= 0 && idx < len(st.annotations) && st.annotations[idx].kind == imgToolCallout {
		tx := imgRect.X + st.annotations[idx].start[0]*imgRect.W
		ty := imgRect.Y + st.annotations[idx].start[1]*imgRect.H
		if math.Hypot(float64(x-tx), float64(y-ty)) <= rad {
			return idx
		}
	}
	return -1
}

func (st *agentImageEditor) hitTestCalloutBubble(c *ui.Context, x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	maxW := max(64, imgRect.W*0.58)
	pad := float32(6)
	if touch {
		pad = 12
	}
	for i := len(st.annotations) - 1; i >= 0; i-- {
		ann := st.annotations[i]
		if ann.kind != imgToolCallout || strings.TrimSpace(ann.text) == "" {
			continue
		}
		fontSize := imageEditorTextFontSize(ann.sizeIdx, refDim)
		tw, th := c.MeasureText(maxW, ui.Span{Text: ann.text, Size: fontSize, Weight: 600})
		padX := max(float32(8), fontSize*0.46)
		padY := max(float32(5), fontSize*0.26)
		boxW := max(fontSize*1.8, tw+padX*2)
		boxH := th + padY*2
		bx := imgRect.X + ann.end[0]*imgRect.W - boxW*0.5
		by := imgRect.Y + ann.end[1]*imgRect.H - boxH*0.5
		bx = max(imgRect.X+4, min(imgRect.X+imgRect.W-boxW-4, bx))
		by = max(imgRect.Y+4, min(imgRect.Y+imgRect.H-boxH-4, by))
		if x >= bx-pad && x <= bx+boxW+pad && y >= by-pad && y <= by+boxH+pad {
			return i
		}
	}
	return -1
}

func defaultCalloutBubblePos(tip [2]float32) [2]float32 {
	// Place bubble neatly offset above-right of the clicked target, flipping inside bounds near edges.
	dx := float32(0.16)
	dy := float32(-0.18)
	if tip[0] > 0.72 {
		dx = -0.18
	}
	if tip[1] < 0.26 {
		dy = 0.18
	}
	return [2]float32{
		imgEditorClamp01(tip[0] + dx),
		imgEditorClamp01(tip[1] + dy),
	}
}

func (st *agentImageEditor) hitTestTextAnnotation(c *ui.Context, x, y float32, imgRect ui.Rect, touch bool) int {
	refDim := min(imgRect.W, imgRect.H)
	maxW := max(48, imgRect.W*0.86)
	pad := float32(6)
	if touch {
		pad = 12
	}
	for i := len(st.annotations) - 1; i >= 0; i-- {
		ann := st.annotations[i]
		if ann.kind != imgToolText || strings.TrimSpace(ann.text) == "" {
			continue
		}
		fontSize := imageEditorTextFontSize(ann.sizeIdx, refDim)
		tw, th := c.MeasureText(maxW, ui.Span{Text: ann.text, Size: fontSize, Weight: 600})
		padX := max(float32(6), fontSize*0.36)
		padY := max(float32(3), fontSize*0.18)
		boxW := tw + padX*2
		boxH := th + padY*2
		bx := imgRect.X + ann.start[0]*imgRect.W - boxW*0.5
		by := imgRect.Y + ann.start[1]*imgRect.H - boxH*0.5
		bx = max(imgRect.X+2, min(imgRect.X+imgRect.W-boxW-2, bx))
		by = max(imgRect.Y+2, min(imgRect.Y+imgRect.H-boxH-2, by))
		if x >= bx-pad && x <= bx+boxW+pad && y >= by-pad && y <= by+boxH+pad {
			return i
		}
	}
	return -1
}

func imageEditorToolbarButton(
	c *ui.Context, key, label string, size float32, active, enabled bool, accent ui.Color, action func(),
) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Size(size, size).Radius(8).Center().Shrink(0).
		Label(label).Tooltip(label).Disabled(!enabled).OnClick(func() {
		playTouchHapticSelection(c)
		if action != nil {
			action()
		}
	})
	if active {
		btn.Background(accent.Alpha(0.28)).Border(0.75, accent.Alpha(0.72))
	} else if btn.Pressed() && enabled {
		btn.Background(ui.RGBA(255, 255, 255, 0.20))
	} else if touchHover(c, btn) && enabled {
		btn.Background(ui.RGBA(255, 255, 255, 0.11))
	}
	if enabled {
		applyTouchPressScale(c, btn, 0.92, c.Preferences().ReduceMotion)
	}
	return btn
}

func (a *app) agentImageEditorOverlay(c *ui.Context, t *ui.Theme, p uiPalette) {
	a.agentImageEditorOverlayForWindow(c, t, p, false)
}

func (a *app) agentImageEditorOverlayForWindow(c *ui.Context, t *ui.Theme, p uiPalette, inSettingsWindow bool) {
	st := &a.agent.imageEditor
	if !st.open {
		return
	}
	bothOpen := a.win != nil && !a.win.IsDestroyed() && a.settingsWin != nil && !a.settingsWin.IsDestroyed()
	if bothOpen && st.inSettingsWindow != inSettingsWindow {
		return
	}
	if !bothOpen && inSettingsWindow && !st.inSettingsWindow {
		return
	}
	tx := a.tx(c)

	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	winW, winH := vp.WindowW, vp.WindowH
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	bottomInset := max(vp.SafeBottom, hwBottom)
	isTouch := a.useTouchUI(c)
	isPhone := vp.IsCompact() || winW < 620 || (!a.isDesktopPlatform() && winW < 760)
	dockedTextInput := st.editingText && (isPhone || vp.KeyboardOpen)

	white := ui.RGBA(255, 255, 255, 0.94)
	whiteMuted := ui.RGBA(255, 255, 255, 0.58)
	whiteDim := ui.RGBA(255, 255, 255, 0.30)
	pillBg := ui.RGBA(20, 21, 26, 0.88)
	pillBorder := ui.RGBA(255, 255, 255, 0.14)
	sepCol := ui.RGBA(255, 255, 255, 0.14)

	btnSize := a.touchControlSize(c, 30)
	topPad := max(float32(12), safeTop+8)
	botPad := max(float32(12), bottomInset+8)
	sidePadL := max(float32(12), safeLeft+8)
	sidePadR := max(float32(12), safeRight+8)
	stagePad := float32(12)
	topBarH := max(float32(38), btnSize+8)
	bottomDockH := btnSize*2 + 44
	var availW, availH float32

	if isPhone {
		topPad = max(float32(6), safeTop+4)
		botPad = bottomInset
		if botPad == 0 {
			botPad = 4
		}
		sidePadL = safeLeft
		sidePadR = safeRight
		topBarH = 44
		if dockedTextInput {
			bottomDockH = 98
		} else {
			bottomDockH = 112
		}
		if winH-topPad-botPad-topBarH-bottomDockH < 220 {
			stagePad = 6
		}
		availW = max(float32(160), winW-sidePadL-sidePadR-12-stagePad*2)
		availH = max(float32(96), winH-topPad-botPad-topBarH-bottomDockH-16-stagePad*2)
	} else {
		if dockedTextInput {
			bottomDockH = 104
		}
		availW = max(float32(220), winW-sidePadL-sidePadR-24-stagePad*2)
		availH = max(float32(160), winH-topPad-botPad-topBarH-bottomDockH-36-stagePad*2)
	}

	var iw, ih int
	if st.workingRGBA != nil {
		iw, ih = st.workingRGBA.Bounds().Dx(), st.workingRGBA.Bounds().Dy()
	}
	var dispW, dispH float32
	if iw > 0 && ih > 0 {
		fit := min(1, availW/float32(iw), availH/float32(ih))
		dispW = max(1, float32(math.Round(float64(float32(iw)*fit))))
		dispH = max(1, float32(math.Round(float64(float32(ih)*fit))))
	} else {
		dispW, dispH = min(availW, 420), min(availH, 280)
	}
	panelW := min(max(dispW+stagePad*2, min(availW+stagePad*2, 560)), max(280, winW-safeLeft-safeRight-24))

	// Helper to enter text/callout edit mode for an existing annotation.
	beginEditSelected := func(idx int) {
		if idx < 0 || idx >= len(st.annotations) {
			return
		}
		ann := st.annotations[idx]
		switch ann.kind {
		case imgToolText:
			st.selectedTextIdx = idx
			st.editingText = true
			st.editingTextIdx = idx
			st.editingTextKind = imgToolText
			st.textPos = ann.start
			st.textDraft = ann.text
			st.colorIdx = ann.colorIdx
			st.sizeIdx = ann.sizeIdx
			st.textFillBg = ann.textFillBg
			st.textWantFocus = true
			a.invalidateAllWindows()
		case imgToolCallout:
			st.selectedTextIdx = idx
			st.editingText = true
			st.editingTextIdx = idx
			st.editingTextKind = imgToolCallout
			st.calloutTip = ann.start
			st.textPos = ann.end
			st.textDraft = ann.text
			st.colorIdx = ann.colorIdx
			st.sizeIdx = ann.sizeIdx
			st.textWantFocus = true
			a.invalidateAllWindows()
		}
	}

	// Render undo / redo / reset icon buttons (placed in top bar on phone, main dock on desktop).
	renderHistoryButtons := func(sz float32) {
		canUndo := len(st.undoStack) > 0 && !st.saving
		undoBtn := imageEditorToolbarButton(c, "img-editor-undo", tx.AgentImageEditorUndo(), sz, false, canUndo, p.Accent, func() {
			st.commitInlineText()
			if st.undo() {
				a.invalidateAllWindows()
			}
		})
		undoBtn.Children(func() {
			col := whiteDim
			if canUndo {
				col = white
			}
			imgEditUndoIcon.standardView(c, col)
		})

		canRedo := len(st.redoStack) > 0 && !st.saving
		redoBtn := imageEditorToolbarButton(c, "img-editor-redo", tx.AgentImageEditorRedo(), sz, false, canRedo, p.Accent, func() {
			st.commitInlineText()
			if st.redo() {
				a.invalidateAllWindows()
			}
		})
		redoBtn.Children(func() {
			col := whiteDim
			if canRedo {
				col = white
			}
			imgEditRedoIcon.standardView(c, col)
		})

		canReset := st.hasEdits() && !st.saving
		resetBtn := imageEditorToolbarButton(c, "img-editor-reset", tx.AgentImageEditorReset(), sz, false, canReset, p.Accent, func() {
			if st.resetAll() {
				a.invalidateAllWindows()
			}
		})
		resetBtn.Children(func() {
			col := whiteDim
			if canReset {
				col = white
			}
			imgEditResetIcon.standardView(c, col)
		})
	}

	// Render size dots + optional text-bg toggle + color swatches; keepFocus keeps iOS keyboard open.
	renderStyleControls := func(ctrlSize float32, keepFocus, includeContextual bool) {
		sizeLabels := [3]string{
			tx.AgentImageEditorSizeSmall(),
			tx.AgentImageEditorSizeMedium(),
			tx.AgentImageEditorSizeLarge(),
		}
		dotSizes := [3]float32{5, 8, 11}
		for idx := range 3 {
			sIdx := idx
			active := st.sizeIdx == sIdx
			b := imageEditorToolbarButton(c, "img-editor-size-"+strconv.Itoa(sIdx), sizeLabels[sIdx], ctrlSize, active, true, p.Accent, func() {
				st.sizeIdx = sIdx
				if st.selectedTextIdx >= 0 && st.selectedTextIdx < len(st.annotations) && isSelectableAnnotationKind(st.annotations[st.selectedTextIdx].kind) && !st.editingText {
					st.pushUndo()
					st.annotations[st.selectedTextIdx].sizeIdx = sIdx
				}
				a.invalidateAllWindows()
			})
			if keepFocus {
				b.KeepFocus()
			}
			b.Children(func() {
				ds := dotSizes[sIdx]
				dotCol := white
				if active {
					dotCol = p.Accent
				}
				ui.Box(c).Size(ds, ds).Radius(ds * 0.5).Background(dotCol)
			})
		}

		if includeContextual && st.tool == imgToolStep {
			ui.Box(c).Size(1, 14).Background(sepCol).Shrink(0)
			nextNum := strconv.Itoa(st.nextStepNumber())
			ui.Row(c.Key("img-editor-step-next")).Height(ctrlSize).Padding(0, 8).Radius(7).AlignItems(ui.Center).Shrink(0).
				Background(ui.RGBA(255, 255, 255, 0.08)).Children(func() {
				ui.Text(c, tx.AgentImageEditorStepNext(nextNum)).FontSize(11).FontWeight(600).
					TextColor(whiteMuted).FontFeatures("tnum").SingleLine()
			})
		}

		showTextBg := (includeContextual && st.tool == imgToolText) || (!includeContextual && st.editingTextKind == imgToolText)
		if showTextBg {
			ui.Box(c).Size(1, 14).Background(sepCol).Shrink(0)
			bgBtn := imageEditorToolbarButton(c, "img-editor-text-bg", tx.AgentImageEditorTextBgToggle(), ctrlSize, st.textFillBg, true, p.Accent, func() {
				st.textFillBg = !st.textFillBg
				if st.selectedTextIdx >= 0 && st.selectedTextIdx < len(st.annotations) && st.annotations[st.selectedTextIdx].kind == imgToolText && !st.editingText {
					st.pushUndo()
					st.annotations[st.selectedTextIdx].textFillBg = st.textFillBg
				}
				a.invalidateAllWindows()
			})
			if keepFocus {
				bgBtn.KeepFocus()
			}
			bgBtn.Children(func() {
				col := whiteMuted
				if st.textFillBg {
					col = white
				}
				imgEditTextBgIcon.standardView(c, col)
			})
		}

		if includeContextual && (st.tool == imgToolText || st.tool == imgToolStep || st.tool == imgToolCallout) && st.selectedTextIdx >= 0 && st.selectedTextIdx < len(st.annotations) && !st.editingText {
			selKind := st.annotations[st.selectedTextIdx].kind
			if selKind == imgToolText || selKind == imgToolCallout {
				editBtn := imageEditorToolbarButton(c, "img-editor-text-edit", tx.AgentImageEdit(), ctrlSize, false, true, p.Accent, func() {
					beginEditSelected(st.selectedTextIdx)
				})
				editBtn.Children(func() {
					wsEditIcon.standardView(c, white)
				})
			}
			delBtn := imageEditorToolbarButton(c, "img-editor-text-del", tx.AgentImageEditorTextDelete(), ctrlSize, false, true, p.Accent, func() {
				if st.deleteSelectedText() {
					a.invalidateAllWindows()
				}
			})
			delBtn.Children(func() {
				wsTrashIcon.standardView(c, ui.RGB(255, 110, 100))
			})
		}

		ui.Box(c).Size(1, 14).Background(sepCol).Shrink(0)

		dotInner := float32(15)
		if isTouch {
			dotInner = 18
		}
		for idx, col := range imageEditorPalette {
			cIdx := idx
			swCol := col
			selected := st.colorIdx == cIdx
			sw := ui.ButtonBase(c.Key("img-editor-color-"+strconv.Itoa(cIdx))).
				Size(ctrlSize, ctrlSize).Radius(ctrlSize * 0.5).Center().Shrink(0).
				Label(imageEditorColorLabel(tx, cIdx)).Tooltip(imageEditorColorLabel(tx, cIdx)).
				OnClick(func() {
					playTouchHapticSelection(c)
					st.colorIdx = cIdx
					if st.selectedTextIdx >= 0 && st.selectedTextIdx < len(st.annotations) && isSelectableAnnotationKind(st.annotations[st.selectedTextIdx].kind) && !st.editingText {
						st.pushUndo()
						st.annotations[st.selectedTextIdx].colorIdx = cIdx
					}
					a.invalidateAllWindows()
				})
			if keepFocus {
				sw.KeepFocus()
			}
			if selected {
				sw.Border(1.75, white)
			} else if touchHover(c, sw) {
				sw.Border(1, ui.RGBA(255, 255, 255, 0.45))
			}
			sw.Children(func() {
				inner := ui.Box(c).Size(dotInner, dotInner).Radius(dotInner * 0.5).Background(swCol)
				if cIdx == 6 { // Black swatch gets subtle hairline rim so it stays visible on dark bar
					inner.Border(0.75, ui.RGBA(255, 255, 255, 0.45))
				}
			})
		}
	}

	dialog := ui.DialogBase(c.Key("kong-image-editor"), &st.open, func(backdrop, panel ui.Element) {
		if isPhone {
			backdrop.Background(ui.RGB(8, 9, 13)).
				Padding(topPad, sidePadR, botPad, sidePadL)
			panel.Column().FillWidth().FillHeight().Gap(6).AlignItems(ui.Center).
				Label(tx.AgentImageEditorTitle())
		} else {
			backdrop.Background(ui.RGBA(8, 9, 13, 0.88)).Center().
				Padding(topPad, sidePadR, botPad, sidePadL)
			panel.Column().Width(panelW).MaxWidthPercent(98).Gap(10).AlignItems(ui.Center).
				Label(tx.AgentImageEditorTitle())
		}

		if !st.open {
			return
		}

		panel.Children(func() {
			// Keyboard shortcuts registered inside the active modal dialog scope so they are not marked inert.
			if !st.editingText {
				c.OnWindowShortcut(ui.Super, ui.KeyZ, func() {
					if st.undo() {
						a.invalidateAllWindows()
					}
				})
				c.OnWindowShortcut(ui.Ctrl, ui.KeyZ, func() {
					if st.undo() {
						a.invalidateAllWindows()
					}
				})
				c.OnWindowShortcut(ui.Super|ui.Shift, ui.KeyZ, func() {
					if st.redo() {
						a.invalidateAllWindows()
					}
				})
				c.OnWindowShortcut(ui.Ctrl|ui.Shift, ui.KeyZ, func() {
					if st.redo() {
						a.invalidateAllWindows()
					}
				})
				c.OnWindowShortcut(ui.Ctrl, ui.KeyY, func() {
					if st.redo() {
						a.invalidateAllWindows()
					}
				})
				c.OnWindowShortcut(ui.Super, ui.KeyEnter, func() {
					a.saveImageEditor()
				})
				c.OnWindowShortcut(ui.Ctrl, ui.KeyEnter, func() {
					a.saveImageEditor()
				})
				if st.selectedTextIdx >= 0 {
					c.OnWindowShortcut(0, ui.KeyBackspace, func() {
						if st.deleteSelectedText() {
							a.invalidateAllWindows()
						}
					})
					c.OnWindowShortcut(0, ui.KeyDelete, func() {
						if st.deleteSelectedText() {
							a.invalidateAllWindows()
						}
					})
				}
			}

			// 1. Top header bar.
			doneLbl := tx.AgentImageEditorDone()
			if st.saving {
				doneLbl = tx.AgentImageEditorSaving()
			}
			doneEnabled := !st.loading && !st.saving && st.workingRGBA != nil

			if isPhone {
				ui.Row(c.Key("img-editor-head")).FillWidth().Height(topBarH).Padding(0, 10).
					AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Shrink(0).Children(func() {
					cancelBtn := ui.ButtonBase(c.Key("img-editor-cancel")).
						Height(36).Padding(0, 12).Radius(10).Center().Shrink(0).
						Background(pillBg).Border(0.5, pillBorder).
						Label(tx.AgentImageEditorCancel()).Disabled(st.saving).OnClick(func() {
						playTouchHapticSelection(c)
						a.closeImageEditor()
					})
					if cancelBtn.Pressed() {
						cancelBtn.Background(ui.RGBA(255, 255, 255, 0.18))
					}
					applyTouchPressScale(c, cancelBtn, 0.94, c.Preferences().ReduceMotion)
					cancelBtn.Children(func() {
						ui.Text(c, tx.AgentImageEditorCancel()).FontSize(13).FontWeight(500).TextColor(white).SingleLine()
					})

					histBtnSz := float32(34)
					if winW < 360 {
						histBtnSz = 30
					}
					ui.Row(c.Key("img-editor-top-history")).Padding(2, 4).Radius(11).Gap(2).AlignItems(ui.Center).Shrink(0).
						Background(pillBg).Border(0.5, pillBorder).Children(func() {
						renderHistoryButtons(histBtnSz)
					})

					doneBtn := ui.ButtonBase(c.Key("img-editor-done")).
						Height(36).Padding(0, 13).Radius(10).Gap(4).Center().Shrink(0).
						Background(p.Accent).Label(doneLbl).Disabled(!doneEnabled).OnClick(func() {
						playTouchHapticSelection(c)
						a.saveImageEditor()
					})
					if !doneEnabled {
						doneBtn.Opacity(0.5)
					} else if doneBtn.Pressed() {
						doneBtn.Opacity(0.85)
					}
					applyTouchPressScale(c, doneBtn, 0.94, c.Preferences().ReduceMotion)
					doneBtn.Children(func() {
						checkIcon.standardView(c, ui.RGB(255, 255, 255))
						ui.Text(c, doneLbl).FontSize(13).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
					})
				})
			} else {
				ui.Row(c.Key("img-editor-head")).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Shrink(1).Padding(5, 10).Radius(10).
						Background(pillBg).Border(0.5, pillBorder).Children(func() {
						ui.Text(c, st.label).FontSize(12).FontWeight(500).TextColor(white).
							MaxWidth(max(float32(90), panelW-280)).SingleLine().Ellipsis("…")
						if iw > 0 && ih > 0 {
							cropPx := st.crop.pixelBounds(iw, ih)
							ui.Text(c, tx.AgentImagePreviewSize(strconv.Itoa(cropPx.Dx()), strconv.Itoa(cropPx.Dy()))).
								FontSize(11).TextColor(whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)
						}
					})

					ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						cancelBtn := ui.ButtonBase(c.Key("img-editor-cancel")).
							Height(btnSize).Padding(0, 12).Radius(9).Center().Shrink(0).
							Background(pillBg).Border(0.5, pillBorder).
							Label(tx.AgentImageEditorCancel()).Disabled(st.saving).OnClick(func() {
							playTouchHapticSelection(c)
							a.closeImageEditor()
						})
						if cancelBtn.Pressed() {
							cancelBtn.Background(ui.RGBA(255, 255, 255, 0.16))
						} else if touchHover(c, cancelBtn) {
							cancelBtn.Background(ui.RGBA(255, 255, 255, 0.10))
						}
						cancelBtn.Children(func() {
							ui.Text(c, tx.AgentImageEditorCancel()).FontSize(12).FontWeight(500).TextColor(white).SingleLine()
						})

						doneBtn := ui.ButtonBase(c.Key("img-editor-done")).
							Height(btnSize).Padding(0, 14).Radius(9).Gap(5).Center().Shrink(0).
							Background(p.Accent).Label(doneLbl).Disabled(!doneEnabled).OnClick(func() {
							playTouchHapticSelection(c)
							a.saveImageEditor()
						})
						if !doneEnabled {
							doneBtn.Opacity(0.5)
						} else if doneBtn.Pressed() {
							doneBtn.Opacity(0.85)
						}
						applyTouchPressScale(c, doneBtn, 0.95, c.Preferences().ReduceMotion)
						doneBtn.Children(func() {
							checkIcon.standardView(c, ui.RGB(255, 255, 255))
							ui.Text(c, doneLbl).FontSize(12).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
						})
					})
				})
			}

			// 2. Center interactive image canvas stage.
			renderStage := func() {
				stageW := dispW + stagePad*2
				stageH := dispH + stagePad*2
				stage := ui.Box(c.Key("img-editor-stage")).Size(stageW, stageH).Shrink(0)
				if st.loading || st.workingBitmap == nil {
					stage.Center().Radius(12).Background(ui.RGBA(20, 21, 26, 0.72)).Border(0.5, pillBorder).Children(func() {
						msg := tx.AgentImageEditorLoading()
						col := whiteMuted
						if st.errKind == "load" {
							msg = tx.AgentImageEditorLoadFailed()
							col = ui.RGB(255, 110, 100)
						}
						ui.Text(c, msg).FontSize(13).TextColor(col)
					})
					return
				}

				imgLocalRect := ui.Rect{X: stagePad, Y: stagePad, W: dispW, H: dispH}

				switch st.tool {
				case imgToolText:
					stage.Cursor(ui.CursorText)
				case imgToolStep:
					stage.Cursor(ui.CursorPointer)
				case imgToolCrop:
					stage.Cursor(ui.CursorCrosshair)
				default:
					stage.Cursor(ui.CursorCrosshair)
				}

				// Snapshot references for paint closure.
				bmp := st.workingBitmap
				mosaic := st.mosaicGrid
				anns := st.annotations
				activeAnn := st.activeAnn
				if activeAnn == nil && st.editingText {
					if st.editingTextIdx >= 0 && st.editingTextIdx < len(anns) {
						filtered := make([]imageEditorAnnotation, 0, len(anns)-1)
						filtered = append(filtered, anns[:st.editingTextIdx]...)
						filtered = append(filtered, anns[st.editingTextIdx+1:]...)
						anns = filtered
					}
					if st.editingTextKind == imgToolCallout {
						ghost := imageEditorAnnotation{
							kind:     imgToolCallout,
							colorIdx: st.colorIdx,
							sizeIdx:  st.sizeIdx,
							start:    st.calloutTip,
							end:      st.textPos,
							text:     st.textDraft,
						}
						activeAnn = &ghost
					} else if dockedTextInput && st.editingTextKind == imgToolText {
						liveText := st.textDraft
						if strings.TrimSpace(liveText) == "" {
							liveText = "…"
						}
						ghost := imageEditorAnnotation{
							kind:       imgToolText,
							colorIdx:   st.colorIdx,
							sizeIdx:    st.sizeIdx,
							start:      st.textPos,
							text:       liveText,
							textFillBg: st.textFillBg,
						}
						activeAnn = &ghost
					}
				}
				selTextIdx := st.selectedTextIdx
				if st.editingText {
					selTextIdx = -1
				}
				crop := st.crop
				isCropTool := st.tool == imgToolCrop
				touchPaint := isTouch

				stage.Draw(func(pt *ui.Painter, r ui.Rect) {
					imgRect := ui.Rect{X: r.X + stagePad, Y: r.Y + stagePad, W: dispW, H: dispH}
					pt.Shadow(imgRect, 8, 0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.55))
					paintImageEditorScene(pt, imgRect, bmp, mosaic, anns, activeAnn, selTextIdx, true)
					paintCropOverlay(pt, imgRect, crop, isCropTool, touchPaint)
					pt.Stroke(imgRect, ui.RGBA(255, 255, 255, 0.14), 0, 0.5)
				})

				// Declare stage as draggable so touch screens do not cancel pointer drags
				// past touchSlop (8pt) into panning and no ancestor can steal the press,
				// while keeping zero idle hover redraws.
				_, _, _ = stage.Dragged()

				// Capture input directly on the stage canvas.
				stage.HandleInput(func(ev ui.InputEvent) bool {
					if st.saving {
						return false
					}
					toNorm := func(px, py float32) [2]float32 {
						return [2]float32{
							imgEditorClamp01((px - stagePad) / max(1, dispW)),
							imgEditorClamp01((py - stagePad) / max(1, dispH)),
						}
					}
					switch ev.Kind {
					case ui.InputPointerDown:
						if ev.Button != 0 {
							return false
						}
						// If text/callout input is open and user taps canvas, commit it first.
						if st.editingText {
							st.commitInlineText()
							a.invalidateAllWindows()
							return true
						}
						pt := toNorm(ev.X, ev.Y)
						switch st.tool {
						case imgToolBrush:
							st.selectedTextIdx = -1
							st.dragging = true
							st.activeAnn = &imageEditorAnnotation{
								kind:     imgToolBrush,
								colorIdx: st.colorIdx,
								sizeIdx:  st.sizeIdx,
								points:   [][2]float32{pt},
							}
							a.invalidateAllWindows()
							return true

						case imgToolMosaic:
							st.selectedTextIdx = -1
							st.dragging = true
							seen := make(map[imageEditorCell]struct{}, 16)
							var cells []imageEditorCell
							addMosaicCellsForSegment(st.mosaicGrid, pt, pt, imageEditorMosaicRadiusNorm(st.sizeIdx), seen, &cells)
							st.activeMosaicSet = seen
							st.activeAnn = &imageEditorAnnotation{
								kind:        imgToolMosaic,
								sizeIdx:     st.sizeIdx,
								points:      [][2]float32{pt},
								mosaicCells: cells,
							}
							a.invalidateAllWindows()
							return true

						case imgToolRect, imgToolArrow:
							st.selectedTextIdx = -1
							st.dragging = true
							st.activeAnn = &imageEditorAnnotation{
								kind:     st.tool,
								colorIdx: st.colorIdx,
								sizeIdx:  st.sizeIdx,
								start:    pt,
								end:      pt,
							}
							a.invalidateAllWindows()
							return true

						case imgToolStep:
							if hit := st.hitTestStepAnnotation(ev.X, ev.Y, imgLocalRect, isTouch); hit >= 0 {
								st.selectedTextIdx = hit
								st.colorIdx = st.annotations[hit].colorIdx
								st.sizeIdx = st.annotations[hit].sizeIdx
								st.dragging = true
								st.draggingText = true
								st.dragAnnPart = 1
								st.textDragStart = pt
								st.textOrigPos = st.annotations[hit].start
								st.textMoved = false
								a.invalidateAllWindows()
								return true
							}
							// Tap empty area places next sequential numbered badge and allows immediate repositioning.
							st.pushUndo()
							st.annotations = append(st.annotations, imageEditorAnnotation{
								kind:     imgToolStep,
								colorIdx: st.colorIdx,
								sizeIdx:  st.sizeIdx,
								start:    pt,
								stepNum:  st.nextStepNumber(),
							})
							idx := len(st.annotations) - 1
							st.selectedTextIdx = idx
							st.dragging = true
							st.draggingText = true
							st.dragAnnPart = 1
							st.textDragStart = pt
							st.textOrigPos = pt
							st.textMoved = true // Undo already pushed for placement
							a.invalidateAllWindows()
							return true

						case imgToolCallout:
							if tipHit := st.hitTestCalloutTip(ev.X, ev.Y, imgLocalRect, isTouch); tipHit >= 0 {
								st.selectedTextIdx = tipHit
								st.dragging = true
								st.draggingText = true
								st.dragAnnPart = 2
								st.textDragStart = pt
								st.textOrigPos = st.annotations[tipHit].start
								st.textMoved = false
								a.invalidateAllWindows()
								return true
							}
							if hit := st.hitTestCalloutBubble(c, ev.X, ev.Y, imgLocalRect, isTouch); hit >= 0 {
								if ev.Clicks >= 2 {
									beginEditSelected(hit)
									return true
								}
								st.selectedTextIdx = hit
								st.colorIdx = st.annotations[hit].colorIdx
								st.sizeIdx = st.annotations[hit].sizeIdx
								st.dragging = true
								st.draggingText = true
								st.dragAnnPart = 1
								st.textDragStart = pt
								st.textOrigPos = st.annotations[hit].end
								st.textMoved = false
								a.invalidateAllWindows()
								return true
							}
							// Drag from target point to bubble position (or tap to place with smart offset).
							st.selectedTextIdx = -1
							st.dragging = true
							st.activeAnn = &imageEditorAnnotation{
								kind:     imgToolCallout,
								colorIdx: st.colorIdx,
								sizeIdx:  st.sizeIdx,
								start:    pt,
								end:      pt,
							}
							a.invalidateAllWindows()
							return true

						case imgToolText:
							hit := st.hitTestTextAnnotation(c, ev.X, ev.Y, imgLocalRect, isTouch)
							if hit >= 0 {
								if ev.Clicks >= 2 {
									beginEditSelected(hit)
									return true
								}
								// Single click/tap selects and prepares to drag existing text.
								st.selectedTextIdx = hit
								st.dragging = true
								st.draggingText = true
								st.dragAnnPart = 1
								st.textDragStart = pt
								st.textOrigPos = st.annotations[hit].start
								st.textMoved = false
								a.invalidateAllWindows()
								return true
							}
							// Click/tap empty area starts a new text annotation at that spot.
							st.selectedTextIdx = -1
							st.editingText = true
							st.editingTextIdx = -1
							st.editingTextKind = imgToolText
							st.textPos = pt
							st.textDraft = ""
							st.textWantFocus = true
							a.invalidateAllWindows()
							return true

						case imgToolCrop:
							st.selectedTextIdx = -1
							cr := ui.Rect{
								X: imgLocalRect.X + st.crop.X*imgLocalRect.W,
								Y: imgLocalRect.Y + st.crop.Y*imgLocalRect.H,
								W: st.crop.W * imgLocalRect.W,
								H: st.crop.H * imgLocalRect.H,
							}
							h := hitTestCropHandle(ev.X, ev.Y, cr, isTouch)
							if h == imgCropHandleNone {
								return false
							}
							st.dragging = true
							st.cropHandle = h
							st.cropDragStart = pt
							st.cropBeforeDrag = st.crop
							a.invalidateAllWindows()
							return true
						}

					case ui.InputPointerMove:
						if !st.dragging {
							return false
						}
						pt := toNorm(ev.X, ev.Y)
						if st.draggingText {
							idx := st.selectedTextIdx
							if idx >= 0 && idx < len(st.annotations) && isSelectableAnnotationKind(st.annotations[idx].kind) {
								dx := pt[0] - st.textDragStart[0]
								dy := pt[1] - st.textDragStart[1]
								if math.Hypot(float64(dx*dispW), float64(dy*dispH)) >= 1.5 {
									if !st.textMoved {
										st.pushUndo()
										st.textMoved = true
									}
									nextPt := [2]float32{
										imgEditorClamp01(st.textOrigPos[0] + dx),
										imgEditorClamp01(st.textOrigPos[1] + dy),
									}
									if st.annotations[idx].kind == imgToolCallout && st.dragAnnPart == 1 {
										st.annotations[idx].end = nextPt
									} else {
										st.annotations[idx].start = nextPt
									}
									a.invalidateAllWindows()
								}
							}
							return true
						}
						if st.tool == imgToolCrop && st.cropHandle != imgCropHandleNone {
							st.crop = updateCropFromDrag(
								st.cropBeforeDrag, st.cropHandle,
								st.cropDragStart, pt,
								float32(iw), float32(ih), st.cropAspect,
							)
							a.invalidateAllWindows()
							return true
						}
						if st.activeAnn != nil {
							switch st.activeAnn.kind {
							case imgToolBrush:
								last := st.activeAnn.points[len(st.activeAnn.points)-1]
								if math.Hypot(float64((pt[0]-last[0])*dispW), float64((pt[1]-last[1])*dispH)) >= 1.2 {
									st.activeAnn.points = append(st.activeAnn.points, pt)
									a.invalidateAllWindows()
								}
							case imgToolMosaic:
								last := st.activeAnn.points[len(st.activeAnn.points)-1]
								if math.Hypot(float64((pt[0]-last[0])*dispW), float64((pt[1]-last[1])*dispH)) >= 1.2 {
									st.activeAnn.points = append(st.activeAnn.points, pt)
									addMosaicCellsForSegment(
										st.mosaicGrid, last, pt,
										imageEditorMosaicRadiusNorm(st.activeAnn.sizeIdx),
										st.activeMosaicSet, &st.activeAnn.mosaicCells,
									)
									a.invalidateAllWindows()
								}
							case imgToolRect, imgToolArrow, imgToolCallout:
								st.activeAnn.end = pt
								a.invalidateAllWindows()
							}
							return true
						}

					case ui.InputPointerUp:
						if !st.dragging {
							return false
						}
						st.dragging = false
						if st.draggingText {
							st.draggingText = false
							st.dragAnnPart = 0
							st.textMoved = false
							a.invalidateAllWindows()
							return true
						}
						if st.tool == imgToolCrop && st.cropHandle != imgCropHandleNone {
							before := st.cropBeforeDrag
							st.cropHandle = imgCropHandleNone
							if ev.Canceled {
								st.crop = before
							} else if st.crop != before {
								curCrop := st.crop
								st.crop = before
								st.pushUndo()
								st.crop = curCrop
							}
							a.invalidateAllWindows()
							return true
						}
						if st.activeAnn != nil {
							ann := *st.activeAnn
							seenMosaic := st.activeMosaicSet
							st.activeAnn = nil
							st.activeMosaicSet = nil
							if !ev.Canceled {
								endPt := toNorm(ev.X, ev.Y)
								if ann.kind == imgToolCallout {
									ann.end = endPt
									dx := (ann.end[0] - ann.start[0]) * dispW
									dy := (ann.end[1] - ann.start[1]) * dispH
									if math.Hypot(float64(dx), float64(dy)) < 14 {
										ann.end = defaultCalloutBubblePos(ann.start)
									}
									st.editingText = true
									st.editingTextIdx = -1
									st.editingTextKind = imgToolCallout
									st.calloutTip = ann.start
									st.textPos = ann.end
									st.textDraft = ""
									st.textWantFocus = true
									a.invalidateAllWindows()
									return true
								}
								switch ann.kind {
								case imgToolBrush:
									if len(ann.points) > 0 {
										last := ann.points[len(ann.points)-1]
										if math.Hypot(float64((endPt[0]-last[0])*dispW), float64((endPt[1]-last[1])*dispH)) >= 1.2 {
											ann.points = append(ann.points, endPt)
										}
									}
								case imgToolMosaic:
									if len(ann.points) > 0 {
										last := ann.points[len(ann.points)-1]
										if math.Hypot(float64((endPt[0]-last[0])*dispW), float64((endPt[1]-last[1])*dispH)) >= 1.2 {
											ann.points = append(ann.points, endPt)
											if seenMosaic == nil {
												seenMosaic = make(map[imageEditorCell]struct{}, len(ann.mosaicCells)+8)
											}
											addMosaicCellsForSegment(
												st.mosaicGrid, last, endPt,
												imageEditorMosaicRadiusNorm(ann.sizeIdx),
												seenMosaic, &ann.mosaicCells,
											)
										}
									}
								case imgToolRect, imgToolArrow:
									ann.end = endPt
								}
								commit := true
								if ann.kind == imgToolRect || ann.kind == imgToolArrow {
									dx := (ann.end[0] - ann.start[0]) * dispW
									dy := (ann.end[1] - ann.start[1]) * dispH
									if math.Hypot(float64(dx), float64(dy)) < 4 {
										commit = false
									}
								}
								if commit {
									st.pushUndo()
									st.annotations = append(st.annotations, ann)
								}
							}
							a.invalidateAllWindows()
							return true
						}
					}
					return false
				})

				// Desktop inline floating text editor positioned over the clicked spot on canvas.
				if st.editingText && !dockedTextInput {
					stage.Children(func() {
						boxW := min(max(float32(180), dispW*0.52), max(float32(180), stageW-16))
						boxH := float32(36)
						txX := stagePad + st.textPos[0]*dispW - boxW*0.5
						txY := stagePad + st.textPos[1]*dispH - boxH*0.5
						txX = max(4, min(stageW-boxW-4, txX))
						txY = max(4, min(stageH-boxH-4, txY))

						row := ui.Row(c.Key("img-editor-inline-text-wrap")).
							Absolute().Left(txX).Top(txY).Width(boxW).Height(boxH).
							Padding(0, 6, 0, 10).Radius(9).Gap(6).AlignItems(ui.Center).
							Background(ui.RGBA(18, 19, 24, 0.94)).
							Border(1.25, imageEditorColorAt(st.colorIdx)).
							Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.45))

						row.Children(func() {
							placeholder := tx.AgentImageEditorTextPlaceholder()
							if st.editingTextKind == imgToolCallout {
								placeholder = tx.AgentImageEditorCalloutPlaceholder()
							}
							in := ui.TextInputBase(c.Key("img-editor-inline-text-in"), &st.textDraft).
								Bind(&st.textInputHandle).
								Grow(1).MinWidth(0).FontSize(13).
								TextColor(white).CaretColor(imageEditorColorAt(st.colorIdx)).
								Placeholder(placeholder).
								PlaceholderColor(whiteMuted).
								Label(placeholder)
							if st.textWantFocus {
								st.textWantFocus = false
								st.textInputHandle.Focus(c)
							}
							in.OnSubmit(func() {
								st.commitInlineText()
								a.invalidateAllWindows()
							})
							in.OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape {
									st.cancelInlineText()
									a.invalidateAllWindows()
									return true
								}
								return false
							})

							confirmBtn := ui.ButtonBase(c.Key("img-editor-inline-text-ok")).
								Size(24, 24).Radius(6).Center().Shrink(0).
								Background(p.Accent).
								Label(tx.AgentImageEditorTextConfirm()).
								Tooltip(tx.AgentImageEditorTextConfirm()).
								OnClick(func() {
									st.commitInlineText()
									a.invalidateAllWindows()
								})
							confirmBtn.Children(func() {
								checkIcon.standardView(c, ui.RGB(255, 255, 255))
							})
						})
					})
				}
			}

			if isPhone {
				ui.Column(c.Key("img-editor-stage-wrap")).FillWidth().Grow(1).MinHeight(0).Center().Gap(4).Children(func() {
					if !dockedTextInput && iw > 0 && ih > 0 && (st.tool == imgToolCrop || st.rotation != 0) {
						cropPx := st.crop.pixelBounds(iw, ih)
						ui.Row(c.Key("img-editor-dim-pill")).Padding(2, 8).Radius(8).
							Background(pillBg).Border(0.5, pillBorder).Children(func() {
							ui.Text(c, tx.AgentImagePreviewSize(strconv.Itoa(cropPx.Dx()), strconv.Itoa(cropPx.Dy()))).
								FontSize(10.5).FontWeight(500).TextColor(whiteMuted).FontFeatures("tnum").SingleLine()
						})
					}
					renderStage()
				})
			} else {
				renderStage()
			}

			// Inline error banner if export/save failed.
			if st.errKind == "save" {
				ui.Row(c.Key("img-editor-err")).Padding(4, 10).Radius(8).Shrink(0).
					Background(ui.RGBA(220, 50, 47, 0.22)).Border(0.5, ui.RGBA(255, 100, 95, 0.50)).Children(func() {
					ui.Text(c, tx.AgentImageEditorSaveFailed()).FontSize(11.5).TextColor(ui.RGB(255, 160, 155)).SingleLine()
				})
			}

			// 3. Keyboard-docked text/callout editor bar (mobile phone or whenever software keyboard is open).
			if dockedTextInput {
				kbDock := ui.Column(c.Key("img-editor-kb-dock")).FillWidth().Gap(4).Padding(4, 0, 4, 0).Shrink(0).
					Background(ui.RGB(18, 19, 24)).BorderWidth(0.5, 0, 0, 0).BorderColor(pillBorder)
				if !isPhone {
					kbDock.Radius(12).Border(0.5, pillBorder)
				}
				kbDock.Children(func() {
					styleScroll := ui.ScrollHorizontal(c.Key("img-editor-kb-style-scroll")).FillWidth().Height(38).Shrink(0).
						TrackScroll(&st.optBarScroll)
					applyHorizontalScrollFadeMask(styleScroll, &st.optBarScroll)
					styleScroll.Children(func() {
						ui.Row(c.Key("img-editor-options")).Padding(3, 10).Gap(5).AlignItems(ui.Center).Children(func() {
							renderStyleControls(32, true, false)
						})
					})

					ui.Row(c.Key("img-editor-inline-text-wrap")).FillWidth().Height(46).Padding(4, 10).Gap(8).AlignItems(ui.Center).Children(func() {
						cancelEditBtn := ui.ButtonBase(c.Key("img-editor-inline-text-cancel")).
							Size(36, 36).Radius(9).Center().Shrink(0).
							Background(ui.RGBA(255, 255, 255, 0.10)).
							Label(tx.AgentImageEditorCancel()).
							OnClick(func() {
								playTouchHapticSelection(c)
								st.cancelInlineText()
								a.invalidateAllWindows()
							})
						cancelEditBtn.Children(func() {
							closeIcon.standardView(c, whiteMuted)
						})

						placeholder := tx.AgentImageEditorTextPlaceholder()
						if st.editingTextKind == imgToolCallout {
							placeholder = tx.AgentImageEditorCalloutPlaceholder()
						}
						ui.Row(c).Grow(1).MinWidth(0).Height(38).Padding(0, 10).Radius(10).AlignItems(ui.Center).
							Background(ui.RGBA(255, 255, 255, 0.10)).
							Border(1.25, imageEditorColorAt(st.colorIdx).Alpha(0.85)).Children(func() {
							in := ui.TextInputBase(c.Key("img-editor-inline-text-in"), &st.textDraft).
								Bind(&st.textInputHandle).
								Grow(1).MinWidth(0).FontSize(15).
								TextColor(white).CaretColor(imageEditorColorAt(st.colorIdx)).
								Placeholder(placeholder).
								PlaceholderColor(whiteMuted).
								Label(placeholder)
							if st.textWantFocus {
								st.textWantFocus = false
								st.textInputHandle.Focus(c)
							}
							in.OnSubmit(func() {
								st.commitInlineText()
								a.invalidateAllWindows()
							})
							in.OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape {
									st.cancelInlineText()
									a.invalidateAllWindows()
									return true
								}
								return false
							})
						})

						confirmBtn := ui.ButtonBase(c.Key("img-editor-inline-text-ok")).
							Size(44, 36).Radius(9).Center().Shrink(0).
							Background(p.Accent).
							Label(tx.AgentImageEditorTextConfirm()).
							Tooltip(tx.AgentImageEditorTextConfirm()).
							OnClick(func() {
								playTouchHapticSelection(c)
								st.commitInlineText()
								a.invalidateAllWindows()
							})
						applyTouchPressScale(c, confirmBtn, 0.94, c.Preferences().ReduceMotion)
						confirmBtn.Children(func() {
							checkIcon.standardView(c, ui.RGB(255, 255, 255))
						})
					})
				})
				return
			}

			// 4. Contextual options bar (colors, stroke/font sizes, text fill toggle, crop presets).
			optBtnH := a.touchControlSize(c, 26)
			if isPhone {
				optBtnH = 34
			}
			renderOptionsContent := func() {
				switch st.tool {
				case imgToolBrush, imgToolRect, imgToolArrow, imgToolStep, imgToolCallout, imgToolText:
					renderStyleControls(optBtnH, false, true)

				case imgToolMosaic:
					sizeLabels := [3]string{
						tx.AgentImageEditorSizeSmall(),
						tx.AgentImageEditorSizeMedium(),
						tx.AgentImageEditorSizeLarge(),
					}
					dotSizes := [3]float32{6, 10, 14}
					for idx := range 3 {
						sIdx := idx
						active := st.sizeIdx == sIdx
						b := imageEditorToolbarButton(c, "img-editor-mosaic-size-"+strconv.Itoa(sIdx), sizeLabels[sIdx], optBtnH, active, true, p.Accent, func() {
							st.sizeIdx = sIdx
							a.invalidateAllWindows()
						})
						b.Children(func() {
							ds := dotSizes[sIdx]
							dotCol := white
							if active {
								dotCol = p.Accent
							}
							ui.Box(c).Size(ds, ds).Radius(2.5).Background(dotCol)
						})
					}

				case imgToolCrop:
					presets := []struct {
						aspect imageEditorCropAspect
						key    string
						label  string
					}{
						{imgCropFree, "free", tx.AgentImageEditorCropFree()},
						{imgCrop1x1, "1x1", "1:1"},
						{imgCrop4x3, "4x3", "4:3"},
						{imgCrop16x9, "16x9", "16:9"},
					}
					for _, pr := range presets {
						aspect := pr.aspect
						active := st.cropAspect == aspect
						pb := ui.ButtonBase(c.Key("img-editor-aspect-"+pr.key)).
							Height(optBtnH).Padding(0, 11).Radius(8).Center().Shrink(0).
							Label(pr.label).Tooltip(pr.label).OnClick(func() {
							playTouchHapticSelection(c)
							st.applyCropAspect(aspect)
							a.invalidateAllWindows()
						})
						if active {
							pb.Background(p.Accent.Alpha(0.28)).Border(0.75, p.Accent.Alpha(0.72))
						} else if pb.Pressed() {
							pb.Background(ui.RGBA(255, 255, 255, 0.18))
						} else if touchHover(c, pb) {
							pb.Background(ui.RGBA(255, 255, 255, 0.10))
						}
						pb.Children(func() {
							col := whiteMuted
							if active {
								col = white
							}
							ui.Text(c, pr.label).FontSize(12).FontWeight(500).TextColor(col).SingleLine()
						})
					}
					ui.Box(c).Size(1, 14).Background(sepCol).Shrink(0)
					canResetCrop := !st.crop.isFull()
					rcBtn := ui.ButtonBase(c.Key("img-editor-crop-reset")).
						Height(optBtnH).Padding(0, 11).Radius(8).Center().Shrink(0).
						Label(tx.AgentImageEditorCropReset()).Tooltip(tx.AgentImageEditorCropReset()).
						Disabled(!canResetCrop).OnClick(func() {
						playTouchHapticSelection(c)
						st.pushUndo()
						st.crop = fullNormRect()
						st.cropAspect = imgCropFree
						a.invalidateAllWindows()
					})
					if canResetCrop && touchHover(c, rcBtn) {
						rcBtn.Background(ui.RGBA(255, 255, 255, 0.10))
					}
					rcBtn.Children(func() {
						col := whiteDim
						if canResetCrop {
							col = white
						}
						ui.Text(c, tx.AgentImageEditorCropReset()).FontSize(12).FontWeight(500).TextColor(col).SingleLine()
					})
				}
			}

			// 5. Primary tools definition.
			tools := []struct {
				tool       imageEditorTool
				key        string
				label      string
				shortLabel string
				icon       iconRef
			}{
				{imgToolBrush, "brush", tx.AgentImageEditorToolBrush(), tx.AgentImageEditorToolBrush(), imgEditBrushIcon},
				{imgToolRect, "rect", tx.AgentImageEditorToolRect(), tx.AgentImageEditorToolRectShort(), imgEditRectIcon},
				{imgToolArrow, "arrow", tx.AgentImageEditorToolArrow(), tx.AgentImageEditorToolArrow(), imgEditArrowIcon},
				{imgToolStep, "step", tx.AgentImageEditorToolStep(), tx.AgentImageEditorToolStepShort(), imgEditStepIcon},
				{imgToolCallout, "callout", tx.AgentImageEditorToolCallout(), tx.AgentImageEditorToolCalloutShort(), imgEditCalloutIcon},
				{imgToolText, "text", tx.AgentImageEditorToolText(), tx.AgentImageEditorToolText(), imgEditTextIcon},
				{imgToolMosaic, "mosaic", tx.AgentImageEditorToolMosaic(), tx.AgentImageEditorToolMosaic(), imgEditMosaicIcon},
				{imgToolCrop, "crop", tx.AgentImageEditorToolCrop(), tx.AgentImageEditorToolCrop(), imgEditCropIcon},
			}

			if isPhone {
				// Mobile bottom dock: two clean single-row horizontally scrollable strips (never wrap into tall multi-row clutter).
				ui.Column(c.Key("img-editor-mobile-dock")).FillWidth().Gap(4).Padding(4, 0, 2, 0).Shrink(0).
					Background(ui.RGB(14, 15, 20)).BorderWidth(0.5, 0, 0, 0).BorderColor(pillBorder).Children(func() {
					optScroll := ui.ScrollHorizontal(c.Key("img-editor-opt-scroll")).FillWidth().Height(42).Shrink(0).
						TrackScroll(&st.optBarScroll)
					applyHorizontalScrollFadeMask(optScroll, &st.optBarScroll)
					optScroll.Children(func() {
						ui.Row(c.Key("img-editor-options")).Padding(4, 10).Gap(5).AlignItems(ui.Center).Children(renderOptionsContent)
					})

					toolScroll := ui.ScrollHorizontal(c.Key("img-editor-tool-scroll")).FillWidth().Height(58).Shrink(0).
						TrackScroll(&st.toolBarScroll)
					applyHorizontalScrollFadeMask(toolScroll, &st.toolBarScroll)
					toolScroll.Children(func() {
						ui.Row(c.Key("img-editor-toolbar")).Padding(4, 10).Gap(6).AlignItems(ui.Center).Children(func() {
							for _, td := range tools {
								tl := td.tool
								ic := td.icon
								shortLbl := td.shortLabel
								active := st.tool == tl
								b := ui.ButtonBase(c.Key("img-editor-tool-"+td.key)).
									MinWidth(48).Height(50).Padding(4, 6).Radius(11).
									Column().Center().Gap(3).Shrink(0).
									Label(td.label).Disabled(st.saving).OnClick(func() {
									playTouchHapticSelection(c)
									st.commitInlineText()
									st.tool = tl
									if !isSelectableAnnotationKind(tl) {
										st.selectedTextIdx = -1
									}
									a.invalidateAllWindows()
								})
								if active {
									b.Background(p.Accent.Alpha(0.28)).Border(0.75, p.Accent.Alpha(0.72))
								} else if b.Pressed() && !st.saving {
									b.Background(ui.RGBA(255, 255, 255, 0.16))
								}
								applyTouchPressScale(c, b, 0.93, c.Preferences().ReduceMotion)
								b.Children(func() {
									col := whiteMuted
									if active {
										col = white
									}
									ic.standardView(c, col)
									ui.Text(c, shortLbl).FontSize(10).FontWeight(500).TextColor(col).SingleLine()
								})
							}

							ui.Box(c).Size(1, 24).Background(sepCol).Shrink(0)

							rotEnabled := !st.loading && !st.saving && st.workingRGBA != nil
							rotBtn := ui.ButtonBase(c.Key("img-editor-rotate")).
								MinWidth(48).Height(50).Padding(4, 6).Radius(11).
								Column().Center().Gap(3).Shrink(0).
								Label(tx.AgentImageEditorRotate()).Disabled(!rotEnabled).OnClick(func() {
								playTouchHapticSelection(c)
								st.rotate90CW()
								a.invalidateAllWindows()
							})
							if rotBtn.Pressed() && rotEnabled {
								rotBtn.Background(ui.RGBA(255, 255, 255, 0.16))
							}
							if rotEnabled {
								applyTouchPressScale(c, rotBtn, 0.93, c.Preferences().ReduceMotion)
							}
							rotBtn.Children(func() {
								col := whiteDim
								if rotEnabled {
									col = white
								}
								imgEditRotateIcon.standardView(c, col)
								ui.Text(c, tx.AgentImageEditorRotateShort()).FontSize(10).FontWeight(500).TextColor(col).SingleLine()
							})
						})
					})
				})
			} else {
				// Desktop floating two-tier pills.
				ui.Row(c.Key("img-editor-options")).Padding(4, 8).Radius(11).Gap(6).AlignItems(ui.Center).Wrap().
					Background(pillBg).Border(0.5, pillBorder).Children(renderOptionsContent)

				toolBtnSize := btnSize
				ui.Row(c.Key("img-editor-toolbar")).Padding(4, 6).Radius(12).Gap(4).AlignItems(ui.Center).Wrap().
					Background(pillBg).Border(0.5, pillBorder).Children(func() {
					for _, td := range tools {
						tl := td.tool
						ic := td.icon
						active := st.tool == tl
						b := imageEditorToolbarButton(c, "img-editor-tool-"+td.key, td.label, toolBtnSize, active, !st.saving, p.Accent, func() {
							st.commitInlineText()
							st.tool = tl
							if !isSelectableAnnotationKind(tl) {
								st.selectedTextIdx = -1
							}
							a.invalidateAllWindows()
						})
						b.Children(func() {
							col := whiteMuted
							if active {
								col = white
							}
							ic.standardView(c, col)
						})
					}

					ui.Box(c).Size(1, 18).Background(sepCol).Shrink(0)

					// Rotate 90 deg CW.
					rotEnabled := !st.loading && !st.saving && st.workingRGBA != nil
					rotBtn := imageEditorToolbarButton(c, "img-editor-rotate", tx.AgentImageEditorRotate(), toolBtnSize, false, rotEnabled, p.Accent, func() {
						st.rotate90CW()
						a.invalidateAllWindows()
					})
					rotBtn.Children(func() {
						col := whiteDim
						if rotEnabled {
							col = white
						}
						imgEditRotateIcon.standardView(c, col)
					})

					renderHistoryButtons(toolBtnSize)
				})
			}
		})
	})

	if dialog.Dismissed() {
		if st.editingText {
			st.open = true
			st.commitInlineText()
			a.invalidateAllWindows()
		} else if !st.saving {
			a.closeImageEditor()
		} else {
			st.open = true
		}
	}
}
