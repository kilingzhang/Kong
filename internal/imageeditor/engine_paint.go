package imageeditor

import (
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func paintImageEditorAnnotation(p *ui.Painter, imgRect ui.Rect, mosaic MosaicGrid, ann Annotation, selected bool) {
	refDim := min(imgRect.W, imgRect.H)
	col := ColorAt(ann.ColorIdx)
	strokeW := StrokeWidth(ann.SizeIdx, refDim)

	switch ann.Kind {
	case ToolMosaic:
		paintMosaicAnnotation(p, imgRect, mosaic, ann)
	case ToolBrush:
		paintBrushAnnotation(p, imgRect, ann, col, strokeW)
	case ToolRect:
		paintRectAnnotation(p, imgRect, ann, col, strokeW)
	case ToolArrow:
		paintArrowAnnotation(p, imgRect, ann, col, strokeW)
	case ToolStep:
		paintStepAnnotation(p, imgRect, ann, refDim, col, selected)
	case ToolCallout:
		paintCalloutAnnotation(p, imgRect, ann, refDim, col, selected)
	case ToolText:
		paintTextAnnotation(p, imgRect, ann, refDim, col, selected)
	}
}

func paintMosaicAnnotation(p *ui.Painter, imgRect ui.Rect, mosaic MosaicGrid, ann Annotation) {
	if mosaic.Cols <= 0 || mosaic.Rows <= 0 || mosaic.ImgW <= 0 || mosaic.ImgH <= 0 {
		return
	}
	sx := imgRect.W / float32(mosaic.ImgW)
	sy := imgRect.H / float32(mosaic.ImgH)
	for _, cell := range ann.MosaicCells {
		if cell.GX < 0 || cell.GX >= mosaic.Cols || cell.GY < 0 || cell.GY >= mosaic.Rows {
			continue
		}
		x0 := float32(cell.GX * mosaic.CellSize)
		y0 := float32(cell.GY * mosaic.CellSize)
		x1 := float32(min(mosaic.ImgW, (cell.GX+1)*mosaic.CellSize))
		y1 := float32(min(mosaic.ImgH, (cell.GY+1)*mosaic.CellSize))
		r := ui.Rect{
			X: imgRect.X + x0*sx,
			Y: imgRect.Y + y0*sy,
			W: (x1 - x0) * sx,
			H: (y1 - y0) * sy,
		}
		// Slight overlap prevents hairline seams at fractional scale factors.
		r.W += 0.5
		r.H += 0.5
		p.Fill(r, mosaic.Colors[cell.GY*mosaic.Cols+cell.GX], 0)
	}
}

func paintBrushAnnotation(p *ui.Painter, imgRect ui.Rect, ann Annotation, col s.Color, strokeW float32) {
	if len(ann.Points) == 0 {
		return
	}
	if len(ann.Points) == 1 {
		cx := imgRect.X + ann.Points[0][0]*imgRect.W
		cy := imgRect.Y + ann.Points[0][1]*imgRect.H
		r := strokeW * 0.5
		p.Fill(ui.Rect{X: cx - r, Y: cy - r, W: strokeW, H: strokeW}, col, r)
		return
	}
	sampled := sampleBrushPolyline(ann.Points, imgRect)
	if len(sampled) >= 2 {
		p.StrokePolyline(sampled, strokeW, col)
	}
}

func paintRectAnnotation(p *ui.Painter, imgRect ui.Rect, ann Annotation, col s.Color, strokeW float32) {
	x0 := imgRect.X + ann.Start[0]*imgRect.W
	y0 := imgRect.Y + ann.Start[1]*imgRect.H
	x1 := imgRect.X + ann.End[0]*imgRect.W
	y1 := imgRect.Y + ann.End[1]*imgRect.H
	rx := min(x0, x1)
	ry := min(y0, y1)
	rw := max(x0, x1) - rx
	rh := max(y0, y1) - ry
	if rw < 1 && rh < 1 {
		return
	}
	rad := min(strokeW*1.2, min(rw, rh)*0.2)
	p.Border(ui.Rect{X: rx, Y: ry, W: rw, H: rh}, col, strokeW, rad)
}

func paintArrowAnnotation(p *ui.Painter, imgRect ui.Rect, ann Annotation, col s.Color, strokeW float32) {
	x0 := imgRect.X + ann.Start[0]*imgRect.W
	y0 := imgRect.Y + ann.Start[1]*imgRect.H
	x1 := imgRect.X + ann.End[0]*imgRect.W
	y1 := imgRect.Y + ann.End[1]*imgRect.H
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
}

func paintStepAnnotation(p *ui.Painter, imgRect ui.Rect, ann Annotation, refDim float32, col s.Color, selected bool) {
	num := ann.StepNum
	if num <= 0 {
		num = 1
	}
	r := StepRadius(ann.SizeIdx, refDim)
	cx := max(imgRect.X+r+2, min(imgRect.X+imgRect.W-r-2, imgRect.X+ann.Start[0]*imgRect.W))
	cy := max(imgRect.Y+r+2, min(imgRect.Y+imgRect.H-r-2, imgRect.Y+ann.Start[1]*imgRect.H))
	circleRect := ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}
	p.Shadow(circleRect, r, 0, 2, 7, 0, s.RGBA(0, 0, 0, 0.42))
	p.Fill(circleRect, col, r)
	rimCol := s.RGBA(255, 255, 255, 0.94)
	if col == Palette[5] { // White badge gets dark contrast rim
		rimCol = s.RGBA(28, 28, 30, 0.72)
	}
	p.Border(circleRect, rimCol, max(float32(1.5), r*0.11), r)

	numText := strconv.Itoa(num)
	fontSize := r * 1.12
	if len(numText) >= 2 {
		fontSize = r * 0.90
	}
	ink := TextInkForFill(col)
	span := ui.Span{Text: numText, Style: s.Of(s.FontSize(fontSize), s.FontWeight(700), s.TextColor(ink))}
	tw, th := measure(p, 0, span)
	p.RichText(cx-tw*0.5, cy-th*0.5, 0, span)

	if selected {
		selR := r + 4
		p.StrokeDashed(ui.Rect{X: cx - selR, Y: cy - selR, W: selR * 2, H: selR * 2}, s.RGBA(255, 255, 255, 0.94), selR, 1.25)
	}
}

func paintCalloutAnnotation(p *ui.Painter, imgRect ui.Rect, ann Annotation, refDim float32, col s.Color, selected bool) {
	displayText := strings.TrimSpace(ann.Text)
	ghost := false
	if displayText == "" {
		displayText = "…"
		ghost = true
	}
	fontSize := TextFontSize(ann.SizeIdx, refDim)
	maxW := max(64, imgRect.W*0.58)
	span := ui.Span{Text: displayText, Style: s.Of(s.FontSize(fontSize), s.FontWeight(600), s.TextColor(TextInkForFill(col)))}
	tw, th := measure(p, maxW, span)
	padX := max(float32(8), fontSize*0.46)
	padY := max(float32(5), fontSize*0.26)
	boxW := max(fontSize*1.8, tw+padX*2)
	boxH := th + padY*2

	bx := (imgRect.X + ann.End[0]*imgRect.W) - boxW*0.5
	by := (imgRect.Y + ann.End[1]*imgRect.H) - boxH*0.5
	bx = max(imgRect.X+4, min(imgRect.X+imgRect.W-boxW-4, bx))
	by = max(imgRect.Y+4, min(imgRect.Y+imgRect.H-boxH-4, by))
	box := ui.Rect{X: bx, Y: by, W: boxW, H: boxH}
	rad := max(float32(7), fontSize*0.36)

	tx := imgRect.X + ann.Start[0]*imgRect.W
	ty := imgRect.Y + ann.Start[1]*imgRect.H
	bcx, bcy := bx+boxW*0.5, by+boxH*0.5
	dx, dy := tx-bcx, ty-bcy
	dist := float32(math.Hypot(float64(dx), float64(dy)))
	tipOutside := tx < bx || tx > bx+boxW || ty < by || ty > by+boxH

	fillCol := col
	if ghost {
		fillCol = col.Alpha(0.75)
	}
	rimCol := s.RGBA(255, 255, 255, 0.88)
	if col == Palette[5] {
		rimCol = s.RGBA(28, 28, 30, 0.55)
	}

	// Seamless triangular speech-bubble pointer tail aiming at ann.Start.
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
		p.Border(dotRect, rimCol, 1.25, dotR)
	}

	p.Shadow(box, rad, 0, 3, 10, 0, s.RGBA(0, 0, 0, 0.36))
	p.Fill(box, fillCol, rad)
	p.Border(box, rimCol, 1.25, rad)
	p.RichText(bx+padX, by+padY, maxW, span)

	if selected {
		selBox := ui.Rect{X: bx - 3, Y: by - 3, W: boxW + 6, H: boxH + 6}
		p.StrokeDashed(selBox, s.RGBA(255, 255, 255, 0.94), rad+2, 1.25)
		// Draggable pointer tip handle.
		hr := float32(6)
		hRect := ui.Rect{X: tx - hr, Y: ty - hr, W: hr * 2, H: hr * 2}
		p.Fill(hRect, s.RGB(255, 255, 255), hr)
		p.Border(hRect, col, 2, hr)
	}
}

func paintTextAnnotation(p *ui.Painter, imgRect ui.Rect, ann Annotation, refDim float32, col s.Color, selected bool) {
	if strings.TrimSpace(ann.Text) == "" {
		return
	}
	fontSize := TextFontSize(ann.SizeIdx, refDim)
	maxW := max(48, imgRect.W*0.86)
	span := ui.Span{Text: ann.Text, Style: s.Of(s.FontSize(fontSize), s.FontWeight(600), s.TextColor(col))}
	tw, th := measure(p, maxW, span)
	padX := max(float32(6), fontSize*0.36)
	padY := max(float32(3), fontSize*0.18)
	boxW := tw + padX*2
	boxH := th + padY*2

	// Clamp label inside image bounds so annotations near edges stay legible.
	bx := (imgRect.X + ann.Start[0]*imgRect.W) - boxW*0.5
	by := (imgRect.Y + ann.Start[1]*imgRect.H) - boxH*0.5
	bx = max(imgRect.X+2, min(imgRect.X+imgRect.W-boxW-2, bx))
	by = max(imgRect.Y+2, min(imgRect.Y+imgRect.H-boxH-2, by))
	box := ui.Rect{X: bx, Y: by, W: boxW, H: boxH}

	if ann.TextFillBg {
		rad := max(float32(5), fontSize*0.28)
		p.Fill(box, col, rad)
		ink := TextInkForFill(col)
		p.RichText(bx+padX, by+padY, maxW, ui.Span{Text: ann.Text, Style: s.Of(s.FontSize(fontSize), s.FontWeight(600), s.TextColor(ink))})
	} else {
		shadowCol := s.RGBA(0, 0, 0, 0.72)
		if col == Palette[6] { // Dark ink gets subtle light halo
			shadowCol = s.RGBA(255, 255, 255, 0.72)
		}
		off := max(float32(1), fontSize*0.06)
		p.RichText(bx+padX+off, by+padY+off, maxW, ui.Span{Text: ann.Text, Style: s.Of(s.FontSize(fontSize), s.FontWeight(600), s.TextColor(shadowCol))})
		p.RichText(bx+padX, by+padY, maxW, span)
	}
	if selected {
		selBox := ui.Rect{X: bx - 3, Y: by - 3, W: boxW + 6, H: boxH + 6}
		p.StrokeDashed(selBox, s.RGBA(255, 255, 255, 0.92), 6, 1.25)
	}
}

// measure returns the size of span laid out in lines of width, or one line for 0.
func measure(p *ui.Painter, width float32, span ui.Span) (w, h float32) {
	l := p.ShapeRichText([]ui.Span{span}, span.Style, width)
	return l.Width, l.Height
}
