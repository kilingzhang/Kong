package imageeditor

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

type Tool int

const (
	ToolBrush Tool = iota
	ToolRect
	ToolArrow
	ToolStep
	ToolCallout
	ToolText
	ToolMosaic
	ToolCrop
)

type CropAspect int

const (
	CropFree CropAspect = iota
	Crop1x1
	Crop4x3
	Crop16x9
)

type CropHandle int

const (
	CropHandleNone CropHandle = iota
	CropHandleMove
	CropHandleTL
	CropHandleTR
	CropHandleBL
	CropHandleBR
	CropHandleT
	CropHandleB
	CropHandleL
	CropHandleR
)

type NormRect struct {
	X, Y, W, H float32
}

func FullNormRect() NormRect {
	return NormRect{X: 0, Y: 0, W: 1, H: 1}
}

func (r NormRect) IsFull() bool {
	return r.X <= 0.001 && r.Y <= 0.001 && r.W >= 0.999 && r.H >= 0.999
}

func (r NormRect) PixelBounds(w, h int) image.Rectangle {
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

type Cell struct {
	GX, GY int
}

type Annotation struct {
	Kind        Tool
	ColorIdx    int
	SizeIdx     int
	Points      [][2]float32
	Start, End  [2]float32
	StepNum     int
	Text        string
	TextFillBg  bool
	MosaicCells []Cell
}

func CloneAnnotations(src []Annotation) []Annotation {
	if len(src) == 0 {
		return nil
	}
	out := make([]Annotation, len(src))
	for i, a := range src {
		if len(a.Points) > 0 {
			pts := make([][2]float32, len(a.Points))
			copy(pts, a.Points)
			a.Points = pts
		}
		if len(a.MosaicCells) > 0 {
			cells := make([]Cell, len(a.MosaicCells))
			copy(cells, a.MosaicCells)
			a.MosaicCells = cells
		}
		out[i] = a
	}
	return out
}

type Snapshot struct {
	Rotation    int
	Crop        NormRect
	Annotations []Annotation
}

type MosaicGrid struct {
	CellSize int
	Cols     int
	Rows     int
	ImgW     int
	ImgH     int
	Colors   []style.Color
}

var Palette = []style.Color{
	style.RGB(255, 59, 48),  // Red (default)
	style.RGB(255, 204, 0),  // Yellow
	style.RGB(52, 199, 89),  // Green
	style.RGB(10, 132, 255), // Blue
	style.RGB(175, 82, 222), // Purple
	style.RGB(255, 255, 255),
	style.RGB(28, 28, 30),
}

func ColorAt(idx int) style.Color {
	if idx < 0 || idx >= len(Palette) {
		return Palette[0]
	}
	return Palette[idx]
}

func StrokeWidth(sizeIdx int, refDim float32) float32 {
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

func MosaicRadiusNorm(sizeIdx int) float32 {
	switch sizeIdx {
	case 0:
		return 0.022
	case 2:
		return 0.056
	default:
		return 0.036
	}
}

func TextFontSize(sizeIdx int, refDim float32) float32 {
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

func StepRadius(sizeIdx int, refDim float32) float32 {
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

func TextInkForFill(bg style.Color) style.Color {
	// Perceived luminance (0..255) for crisp white/dark contrast on filled badges & callouts.
	lum := 0.299*float32(bg.R) + 0.587*float32(bg.G) + 0.114*float32(bg.B)
	if lum > 165 {
		return style.RGB(20, 20, 24)
	}
	return style.RGB(255, 255, 255)
}

const imageEditorMaxSide = 4096

func RotateNormPointCW(pt [2]float32) [2]float32 {
	return [2]float32{1 - pt[1], pt[0]}
}

func RotateNormRectCW(r NormRect) NormRect {
	return NormRect{
		X: Clamp01(1 - (r.Y + r.H)),
		Y: Clamp01(r.X),
		W: Clamp01(r.H),
		H: Clamp01(r.W),
	}
}

func IsSelectableAnnotationKind(k Tool) bool {
	return k == ToolText || k == ToolStep || k == ToolCallout
}

func Clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func ToRGBA(src image.Image) *image.RGBA {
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

func RotateRGBA90CW(src *image.RGBA, times int) *image.RGBA {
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

func DecodeRGBA(data []byte, ext string) (*image.RGBA, error) {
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
		rendered := ui.Render(func() {
			ui.Image(svg).Fit(ui.FillBox).Style(live.Style(func() style.Attr { return style.Of(style.Width(float32(iw)), style.Height(float32(ih))) }))
		}, iw, ih, 1)
		return rendered, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	rgba := ToRGBA(img)
	if rgba == nil {
		return nil, errors.New("empty decoded image")
	}
	if o := imageEditorEXIFOrientation(data); o > 1 {
		rgba = orientRGBA(rgba, o)
	}
	rgba = downscaleRGBA(rgba, imageEditorMaxSide)
	return rgba, nil
}

func BuildMosaicGrid(img *image.RGBA) MosaicGrid {
	if img == nil {
		return MosaicGrid{}
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return MosaicGrid{}
	}
	cell := max(8, min(32, min(w, h)/36))
	cols := (w + cell - 1) / cell
	rows := (h + cell - 1) / cell
	colors := make([]style.Color, cols*rows)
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
			colors[gy*cols+gx] = style.RGBA(r, g, b, a)
		}
	}
	return MosaicGrid{
		CellSize: cell,
		Cols:     cols,
		Rows:     rows,
		ImgW:     w,
		ImgH:     h,
		Colors:   colors,
	}
}

func AddMosaicCellsForSegment(grid MosaicGrid, a, b [2]float32, radiusNorm float32, seen map[Cell]struct{}, out *[]Cell) {
	if grid.Cols <= 0 || grid.Rows <= 0 || grid.ImgW <= 0 || grid.ImgH <= 0 {
		return
	}
	ref := float32(min(grid.ImgW, grid.ImgH))
	radPx := max(float32(grid.CellSize)*0.65, radiusNorm*ref)
	ax, ay := a[0]*float32(grid.ImgW), a[1]*float32(grid.ImgH)
	bx, by := b[0]*float32(grid.ImgW), b[1]*float32(grid.ImgH)

	minX := min(ax, bx) - radPx
	maxX := max(ax, bx) + radPx
	minY := min(ay, by) - radPx
	maxY := max(ay, by) + radPx

	gx0 := max(0, int(math.Floor(float64(minX)/float64(grid.CellSize))))
	gx1 := min(grid.Cols-1, int(math.Floor(float64(maxX)/float64(grid.CellSize))))
	gy0 := max(0, int(math.Floor(float64(minY)/float64(grid.CellSize))))
	gy1 := min(grid.Rows-1, int(math.Floor(float64(maxY)/float64(grid.CellSize))))

	dx, dy := bx-ax, by-ay
	segLenSq := dx*dx + dy*dy
	radSq := radPx * radPx

	for gy := gy0; gy <= gy1; gy++ {
		cy := (float32(gy) + 0.5) * float32(grid.CellSize)
		for gx := gx0; gx <= gx1; gx++ {
			cx := (float32(gx) + 0.5) * float32(grid.CellSize)
			var t float32
			if segLenSq > 0.0001 {
				t = ((cx-ax)*dx + (cy-ay)*dy) / segLenSq
				t = Clamp01(t)
			}
			px := ax + t*dx
			py := ay + t*dy
			ddx, ddy := cx-px, cy-py
			if ddx*ddx+ddy*ddy <= radSq {
				cell := Cell{GX: gx, GY: gy}
				if _, ok := seen[cell]; !ok {
					seen[cell] = struct{}{}
					*out = append(*out, cell)
				}
			}
		}
	}
}

func CollectMosaicCells(grid MosaicGrid, points [][2]float32, radiusNorm float32) []Cell {
	if len(points) == 0 || grid.Cols <= 0 || grid.Rows <= 0 {
		return nil
	}
	seen := make(map[Cell]struct{}, len(points)*4)
	var cells []Cell
	if len(points) == 1 {
		AddMosaicCellsForSegment(grid, points[0], points[0], radiusNorm, seen, &cells)
		return cells
	}
	for i := 1; i < len(points); i++ {
		AddMosaicCellsForSegment(grid, points[i-1], points[i], radiusNorm, seen, &cells)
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

// ScenePaintSpec describes the scene geometry, layers, and selection for PaintScene.
type ScenePaintSpec struct {
	ImgRect         ui.Rect
	Bitmap          *ui.Bitmap
	Mosaic          MosaicGrid
	Annotations     []Annotation
	Active          *Annotation
	SelectedTextIdx int
	ShowSelection   bool
}

func PaintScene(p *ui.Painter, spec ScenePaintSpec) {
	imgRect, bmp, mosaic := spec.ImgRect, spec.Bitmap, spec.Mosaic
	annotations, activeAnn, selectedTextIdx, showSelection := spec.Annotations, spec.Active, spec.SelectedTextIdx, spec.ShowSelection
	if bmp == nil || imgRect.W <= 0 || imgRect.H <= 0 {
		return
	}
	p.Clip(imgRect, 0, func() {
		p.Image(bmp, imgRect, ui.FillBox)
		for i, ann := range annotations {
			sel := showSelection && i == selectedTextIdx && IsSelectableAnnotationKind(ann.Kind)
			paintImageEditorAnnotation(p, imgRect, mosaic, ann, sel)
		}
		if activeAnn != nil {
			paintImageEditorAnnotation(p, imgRect, mosaic, *activeAnn, false)
		}
	})
}

func ExportPNG(
	workingRGBA *image.RGBA,
	workingBmp *ui.Bitmap,
	mosaic MosaicGrid,
	crop NormRect,
	annotations []Annotation,
) ([]byte, *ui.Bitmap, int, int, error) {
	if workingRGBA == nil {
		return nil, nil, 0, 0, errors.New("no working image")
	}
	fullW, fullH := workingRGBA.Bounds().Dx(), workingRGBA.Bounds().Dy()
	if fullW <= 0 || fullH <= 0 {
		return nil, nil, 0, 0, errors.New("invalid working image dimensions")
	}
	cropPx := crop.PixelBounds(fullW, fullH)
	outW, outH := cropPx.Dx(), cropPx.Dy()
	if outW <= 0 || outH <= 0 {
		return nil, nil, 0, 0, errors.New("invalid crop dimensions")
	}
	if workingBmp == nil {
		workingBmp = ui.NewBitmap(workingRGBA)
	}
	annCopy := CloneAnnotations(annotations)
	rendered := ui.Render(func() {
		ui.Box().Style(live.Style(func() style.Attr { return style.Of(style.Width(float32(outW)), style.Height(float32(outH))) })).Draw(func(p *ui.Painter, r ui.Rect) {
			imgRect := ui.Rect{
				X: r.X - float32(cropPx.Min.X),
				Y: r.Y - float32(cropPx.Min.Y),
				W: float32(fullW),
				H: float32(fullH),
			}
			PaintScene(p, ScenePaintSpec{
				ImgRect: imgRect, Bitmap: workingBmp, Mosaic: mosaic, Annotations: annCopy, SelectedTextIdx: -1,
			})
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
