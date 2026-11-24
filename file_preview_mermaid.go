package main

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const (
	mermaidDiagramMaxWidth  = 1600
	mermaidDiagramMaxHeight = 1200
	mermaidBlockMaxHeight   = 520
)

type mermaidDiagram struct {
	Kind     string // "flow", "sequence"
	Width    float32
	Height   float32
	Flow     *mermaidFlow
	Sequence *mermaidSequence
}

type mermaidFlow struct {
	Direction string
	Nodes     []*mermaidFlowNode
	Edges     []mermaidFlowEdge
}

type mermaidFlowNode struct {
	ID    string
	Label string
	Shape string
	Lines []string
	Layer int
	Order int
	X     float32
	Y     float32
	W     float32
	H     float32
}

type mermaidFlowEdge struct {
	From, To string
	Label    string
	Dotted   bool
	Arrow    bool
}

type mermaidSequence struct {
	Participants []*mermaidParticipant
	Messages     []mermaidSequenceMessage
}

type mermaidParticipant struct {
	ID    string
	Label string
	X     float32
	W     float32
}

type mermaidSequenceMessage struct {
	From, To string
	Text     string
	Dotted   bool
	Y        float32
}

var (
	mermaidFlowHeaderRe     = regexp.MustCompile(`^(?:flowchart|graph)\s+([A-Za-z]{2})?`)
	mermaidFlowEdgeRe       = regexp.MustCompile(`\s*(-->|---|-\.->|==>|--x|--o)\s*(?:\|([^|]*)\|)?\s*`)
	mermaidFlowLabelRe      = regexp.MustCompile(`--\s+([^->|]+?)\s+-->`)
	mermaidNodeExprRe       = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9_-]*)(?:\(\(([^)]*)\)\)|\[([^\]]*)\]|\(([^)]*)\)|\{([^}]*)\})?$`)
	mermaidSeqHeaderRe      = regexp.MustCompile(`^sequenceDiagram\b`)
	mermaidSeqParticipantRe = regexp.MustCompile(`^(?:participant|actor)\s+([A-Za-z0-9_]+)(?:\s+as\s+(.+))?$`)
	mermaidSeqMessageRe     = regexp.MustCompile(`^([A-Za-z0-9_]+)\s*(-->>|->>|-->|->|--x|-x)\s*([A-Za-z0-9_]+)\s*:\s*(.*)$`)
)

func parseMermaidDiagram(code string) *mermaidDiagram {
	lines := strings.Split(strings.ReplaceAll(code, "\r\n", "\n"), "\n")
	first := ""
	for _, line := range lines {
		if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "%%") {
			first = t
			break
		}
	}
	switch {
	case mermaidSeqHeaderRe.MatchString(first):
		return parseMermaidSequence(lines)
	case mermaidFlowHeaderRe.MatchString(first):
		return parseMermaidFlow(lines)
	}
	return nil
}

func parseMermaidFlow(lines []string) *mermaidDiagram {
	flow := &mermaidFlow{Direction: "TD"}
	nodes := make(map[string]*mermaidFlowNode)
	var order []string
	nodeFor := func(expr string) *mermaidFlowNode {
		expr = strings.TrimSpace(expr)
		m := mermaidNodeExprRe.FindStringSubmatch(expr)
		if len(m) == 0 {
			return nil
		}
		id := m[1]
		label := id
		shape := "rect"
		for i, candidate := range []string{m[2], m[3], m[4], m[5]} {
			if candidate != "" {
				label = strings.TrimSpace(strings.Trim(candidate, `"'`))
				switch i {
				case 0:
					shape = "circle"
				case 3:
					shape = "diamond"
				case 2:
					shape = "rounded"
				}
			}
		}
		if existing, ok := nodes[id]; ok {
			if label != id {
				existing.Label = label
			}
			return existing
		}
		n := &mermaidFlowNode{ID: id, Label: label, Shape: shape, Order: len(order)}
		nodes[id] = n
		order = append(order, id)
		return n
	}

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "%%") {
			continue
		}
		if m := mermaidFlowHeaderRe.FindStringSubmatch(line); len(m) > 0 {
			if m[1] != "" {
				flow.Direction = strings.ToUpper(m[1])
			}
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "subgraph ") || lower == "end" ||
			strings.HasPrefix(lower, "style ") || strings.HasPrefix(lower, "classdef ") ||
			strings.HasPrefix(lower, "class ") || strings.HasPrefix(lower, "linkstyle ") ||
			strings.HasPrefix(lower, "click ") || strings.HasPrefix(lower, "direction ") {
			continue
		}
		norm := mermaidFlowLabelRe.ReplaceAllString(line, " -->|$1| ")
		norm = strings.ReplaceAll(norm, "&", " ")
		matches := mermaidFlowEdgeRe.FindAllStringSubmatchIndex(norm, -1)
		if len(matches) == 0 {
			nodeFor(norm)
			continue
		}
		segments := make([]string, 0, len(matches)+1)
		start := 0
		for _, m := range matches {
			segments = append(segments, strings.TrimSpace(norm[start:m[0]]))
			start = m[1]
		}
		segments = append(segments, strings.TrimSpace(norm[start:]))
		for i, m := range matches {
			from := nodeFor(segments[i])
			to := nodeFor(segments[i+1])
			if from == nil || to == nil {
				continue
			}
			op := norm[m[2]:m[3]]
			label := ""
			if len(m) >= 6 && m[4] >= 0 {
				label = strings.TrimSpace(norm[m[4]:m[5]])
			}
			flow.Edges = append(flow.Edges, mermaidFlowEdge{
				From:   from.ID,
				To:     to.ID,
				Label:  label,
				Dotted: strings.Contains(op, "."),
				Arrow:  strings.Contains(op, ">") || strings.Contains(op, "x") || strings.Contains(op, "o"),
			})
		}
	}
	for _, id := range order {
		flow.Nodes = append(flow.Nodes, nodes[id])
	}
	if len(flow.Nodes) == 0 {
		return nil
	}
	return &mermaidDiagram{Kind: "flow", Flow: flow}
}

func parseMermaidSequence(lines []string) *mermaidDiagram {
	seq := &mermaidSequence{}
	participants := make(map[string]*mermaidParticipant)
	var order []string
	partFor := func(id, label string) *mermaidParticipant {
		id = strings.TrimSpace(id)
		label = strings.TrimSpace(strings.Trim(label, `"'`))
		if label == "" {
			label = id
		}
		if p, ok := participants[id]; ok {
			if p.Label == id {
				p.Label = label
			}
			return p
		}
		p := &mermaidParticipant{ID: id, Label: label}
		participants[id] = p
		order = append(order, id)
		return p
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "%%") || mermaidSeqHeaderRe.MatchString(line) {
			continue
		}
		if m := mermaidSeqParticipantRe.FindStringSubmatch(line); len(m) > 0 {
			partFor(m[1], m[2])
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "note ") || lower == "autonumber" ||
			strings.HasPrefix(lower, "activate ") || strings.HasPrefix(lower, "deactivate ") ||
			strings.HasPrefix(lower, "loop ") || strings.HasPrefix(lower, "alt ") ||
			lower == "else" || lower == "end" || strings.HasPrefix(lower, "critical ") ||
			strings.HasPrefix(lower, "opt ") || strings.HasPrefix(lower, "par ") ||
			strings.HasPrefix(lower, "break ") || strings.HasPrefix(lower, "rect ") {
			continue
		}
		if m := mermaidSeqMessageRe.FindStringSubmatch(line); len(m) > 0 {
			from := partFor(m[1], "")
			to := partFor(m[3], "")
			seq.Messages = append(seq.Messages, mermaidSequenceMessage{
				From:   from.ID,
				To:     to.ID,
				Text:   strings.TrimSpace(strings.Trim(m[4], `"'`)),
				Dotted: strings.HasPrefix(m[2], "--"),
			})
		}
	}
	for _, id := range order {
		seq.Participants = append(seq.Participants, participants[id])
	}
	if len(seq.Participants) == 0 {
		return nil
	}
	return &mermaidDiagram{Kind: "sequence", Sequence: seq}
}

func (a *app) renderMermaidBlock(c *ui.Context, p uiPalette, b *markdown.CodeBlockView) {
	tx := a.tx(c)
	if b.Open {
		markdown.DefaultCodeBlock(c, b)
		return
	}
	diagram := parseMermaidDiagram(b.Code())
	if diagram == nil {
		col := ui.Column(c.Key("fp-mermaid-unsupported-" + strconv.Itoa(b.Index))).FillWidth().Gap(4)
		col.Children(func() {
			ui.Text(c, tx.FilePreviewMermaidUnsupported()).FontSize(10.5).TextColor(p.Tertiary).SingleLine()
			markdown.DefaultCodeBlock(c, b)
		})
		return
	}
	layoutMermaid(c, diagram)
	card := ui.Column(c.Key("fp-mermaid-"+strconv.Itoa(b.Index))).FillWidth().Padding(10).Gap(6).Radius(10).
		Background(p.SurfaceSubtle).Border(0.5, p.Border)
	card.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			diagramIcon.standardView(c, p.Accent)
			ui.Text(c, "Mermaid").FontSize(10).FontWeight(600).TextColor(p.Muted).SingleLine()
			ui.Spacer(c)
			b.CopyButton(c)
		})
		scroll := ui.ScrollBoth(c.Key("fp-mermaid-scroll-" + strconv.Itoa(b.Index))).
			FillWidth().MaxHeight(mermaidBlockMaxHeight).MinHeight(60).KeepScrollbars(true)
		scroll.Children(func() {
			box := ui.Box(c.Key("fp-mermaid-canvas-"+strconv.Itoa(b.Index))).Size(diagram.Width, diagram.Height).Shrink(0).Margin(0, ui.Auto)
			box.Draw(func(pt *ui.Painter, r ui.Rect) {
				if diagram.Kind == "flow" {
					drawMermaidFlow(pt, r, p, diagram.Flow)
				} else {
					drawMermaidSequence(pt, r, p, diagram.Sequence)
				}
			})
		})
	})
}

func layoutMermaid(c *ui.Context, d *mermaidDiagram) {
	if d.Kind == "flow" {
		layoutMermaidFlow(c, d.Flow)
		d.Width, d.Height = mermaidFlowExtent(d.Flow)
	} else {
		layoutMermaidSequence(c, d.Sequence)
		d.Width, d.Height = mermaidSequenceExtent(d.Sequence)
	}
	d.Width = min(max(d.Width, 160), mermaidDiagramMaxWidth)
	d.Height = min(max(d.Height, 80), mermaidDiagramMaxHeight)
}

func mermaidTextWidth(c *ui.Context, text string) float32 {
	if text == "" {
		return 0
	}
	w, _ := c.MeasureText(0, ui.Span{Text: text, Size: 12, Weight: 500})
	return w
}

func mermaidWrapLabel(c *ui.Context, label string, maxWidth float32) []string {
	label = strings.TrimSpace(label)
	if label == "" {
		return []string{""}
	}
	if mermaidTextWidth(c, label) <= maxWidth {
		return []string{label}
	}
	runes := []rune(label)
	mid := len(runes) / 2
	best := -1
	for i, r := range runes {
		if unicode.IsSpace(r) || r == '/' || r == '-' || r == '_' {
			if best < 0 || mermaidAbsInt(i-mid) < mermaidAbsInt(best-mid) {
				best = i
			}
		}
	}
	if best < 0 {
		best = mid
	}
	first := strings.TrimSpace(string(runes[:best]))
	second := strings.TrimSpace(string(runes[best:]))
	if first == "" {
		first, second = second, ""
	}
	if second == "" || mermaidTextWidth(c, second) <= maxWidth*1.1 {
		return []string{first, second}
	}
	return []string{first, second}
}

func mermaidAbsInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func layoutMermaidFlow(c *ui.Context, flow *mermaidFlow) {
	if flow == nil {
		return
	}
	byID := make(map[string]*mermaidFlowNode, len(flow.Nodes))
	for _, n := range flow.Nodes {
		byID[n.ID] = n
		lines := mermaidWrapLabel(c, n.Label, 170)
		if len(lines) == 1 && lines[0] == "" {
			lines = []string{n.ID}
		}
		n.Lines = lines
		maxW := float32(0)
		for _, line := range lines {
			maxW = max(maxW, mermaidTextWidth(c, line))
		}
		n.W = max(72, maxW+28)
		n.H = 30 + float32(max(0, len(lines)-1))*15
		if n.Shape == "circle" {
			n.W = max(n.W, n.H+18)
		}
		if n.Shape == "diamond" {
			n.H = max(n.H+24, 52)
			n.W = max(n.W+18, 72)
		}
		n.Layer = 0
	}
	indeg := make(map[string]int)
	for _, e := range flow.Edges {
		if e.From != e.To {
			indeg[e.To]++
		}
	}
	queue := make([]*mermaidFlowNode, 0)
	for _, n := range flow.Nodes {
		if indeg[n.ID] == 0 {
			queue = append(queue, n)
		}
	}
	if len(queue) == 0 {
		queue = append(queue, flow.Nodes[0])
	}
	seen := make(map[string]bool)
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if seen[n.ID] {
			continue
		}
		seen[n.ID] = true
		for _, e := range flow.Edges {
			if e.From != n.ID {
				continue
			}
			to := byID[e.To]
			if to == nil {
				continue
			}
			if to.Layer <= n.Layer {
				to.Layer = n.Layer + 1
			}
			indeg[to.ID]--
			if indeg[to.ID] <= 0 {
				queue = append(queue, to)
			}
		}
	}
	layers := make(map[int][]*mermaidFlowNode)
	maxLayer := 0
	for _, n := range flow.Nodes {
		layers[n.Layer] = append(layers[n.Layer], n)
		maxLayer = max(maxLayer, n.Layer)
	}
	horizontal := flow.Direction == "LR" || flow.Direction == "RL"
	reverse := flow.Direction == "RL" || flow.Direction == "BT"
	layerKeys := make([]int, 0, len(layers))
	for k := range layers {
		layerKeys = append(layerKeys, k)
	}
	sort.Ints(layerKeys)

	pos := float32(0)
	layerExtents := make(map[int]float32)
	for _, key := range layerKeys {
		nodes := layers[key]
		sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Order < nodes[j].Order })
		var extent float32
		if horizontal {
			for _, n := range nodes {
				extent += n.H
			}
			extent += float32(max(0, len(nodes)-1)) * 22
		} else {
			for _, n := range nodes {
				extent += n.W
			}
			extent += float32(max(0, len(nodes)-1)) * 28
		}
		layerExtents[key] = extent
	}
	maxExtent := float32(0)
	for _, extent := range layerExtents {
		maxExtent = max(maxExtent, extent)
	}
	layerSizes := make(map[int]float32)
	for _, key := range layerKeys {
		var size float32
		for _, n := range layers[key] {
			if horizontal {
				size = max(size, n.W)
			} else {
				size = max(size, n.H)
			}
		}
		layerSizes[key] = size
	}
	if reverse {
		// Draw the reversed directions by mirroring the positions at the end.
	}
	for _, key := range layerKeys {
		nodes := layers[key]
		offset := (maxExtent - layerExtents[key]) / 2
		cursor := offset
		layerPos := pos
		if !reverse {
			// pos moves forward; RL and BT are mirrored after layout.
		}
		for _, n := range nodes {
			if horizontal {
				n.X = layerPos
				n.Y = cursor
				cursor += n.H + 22
			} else {
				n.X = cursor
				n.Y = layerPos
				cursor += n.W + 28
			}
		}
		pos += layerSizes[key] + 56
	}
	if reverse {
		extent := float32(0)
		for _, n := range flow.Nodes {
			if horizontal {
				extent = max(extent, n.X+n.W)
			} else {
				extent = max(extent, n.Y+n.H)
			}
		}
		for _, n := range flow.Nodes {
			if horizontal {
				n.X = extent - n.X - n.W
			} else {
				n.Y = extent - n.Y - n.H
			}
		}
	}
}

func mermaidFlowExtent(flow *mermaidFlow) (float32, float32) {
	var w, h float32
	for _, n := range flow.Nodes {
		w = max(w, n.X+n.W)
		h = max(h, n.Y+n.H)
	}
	return w + 24, h + 24
}

func layoutMermaidSequence(c *ui.Context, seq *mermaidSequence) {
	if seq == nil {
		return
	}
	x := float32(16)
	for _, p := range seq.Participants {
		w := max(100, mermaidTextWidth(c, p.Label)+28)
		p.W = w
		p.X = x
		x += w + 24
	}
	y := float32(56)
	for i := range seq.Messages {
		seq.Messages[i].Y = y
		y += 34
	}
}

func mermaidSequenceExtent(seq *mermaidSequence) (float32, float32) {
	var w float32
	for _, p := range seq.Participants {
		w = max(w, p.X+p.W)
	}
	h := float32(56 + len(seq.Messages)*34 + 36)
	return w + 24, h
}

func mermaidParticipantByID(seq *mermaidSequence, id string) *mermaidParticipant {
	for _, p := range seq.Participants {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func drawMermaidFlow(pt *ui.Painter, r ui.Rect, p uiPalette, flow *mermaidFlow) {
	if flow == nil {
		return
	}
	byID := make(map[string]*mermaidFlowNode, len(flow.Nodes))
	for _, n := range flow.Nodes {
		byID[n.ID] = n
	}
	for _, e := range flow.Edges {
		from, to := byID[e.From], byID[e.To]
		if from == nil || to == nil {
			continue
		}
		x0, y0, x1, y1 := mermaidEdgeEnds(from, to)
		drawMermaidEdge(pt, r.X+x0, r.Y+y0, r.X+x1, r.Y+y1, e.Dotted, e.Arrow, p.Muted)
		if e.Label != "" {
			lw := mermaidDrawTextWidth(e.Label)
			mx := (x0 + x1) / 2
			my := (y0 + y1) / 2
			pt.Fill(ui.Rect{X: r.X + mx - lw/2 - 4, Y: r.Y + my - 8, W: lw + 8, H: 16}, p.SurfaceSubtle, 4)
			pt.Text(r.X+mx-lw/2, r.Y+my-7, e.Label, 10, p.Muted)
		}
	}
	for _, n := range flow.Nodes {
		drawMermaidNode(pt, r, p, n)
	}
}

func mermaidEdgeEnds(from, to *mermaidFlowNode) (x0, y0, x1, y1 float32) {
	fx, fy := from.X+from.W/2, from.Y+from.H/2
	tx, ty := to.X+to.W/2, to.Y+to.H/2
	dx, dy := tx-fx, ty-fy
	if math.Abs(float64(dx)) >= math.Abs(float64(dy)) {
		if dx >= 0 {
			return from.X + from.W, fy, to.X, ty
		}
		return from.X, fy, to.X + to.W, ty
	}
	if dy >= 0 {
		return fx, from.Y + from.H, tx, to.Y
	}
	return fx, from.Y, tx, to.Y + to.H
}

func drawMermaidNode(pt *ui.Painter, r ui.Rect, p uiPalette, n *mermaidFlowNode) {
	rect := ui.Rect{X: r.X + n.X, Y: r.Y + n.Y, W: n.W, H: n.H}
	fill := p.SurfaceRaised
	border := p.BorderStrong
	switch n.Shape {
	case "diamond":
		cx, cy := rect.X+rect.W/2, rect.Y+rect.H/2
		w, h := rect.W/float32(math.Sqrt2), rect.H/float32(math.Sqrt2)
		sub := ui.Rect{X: cx - w/2, Y: cy - h/2, W: w, H: h}
		pt.Transform(ui.Rotation(45), cx, cy, func() {
			pt.Fill(sub, fill, 5)
			pt.Stroke(sub, p.Accent.Alpha(0.65), 5, 1.2)
		})
		border = p.Accent.Alpha(0.65)
	case "circle":
		pt.Fill(rect, fill, rect.H/2)
		pt.Stroke(rect, border, rect.H/2, 1)
	default:
		radius := float32(7)
		if n.Shape == "rounded" {
			radius = rect.H / 2
		}
		pt.Fill(rect, fill, radius)
		pt.Stroke(rect, border, radius, 1)
	}
	lineH := float32(15)
	startY := rect.Y + (rect.H-float32(len(n.Lines))*lineH)/2 + 2
	for i, line := range n.Lines {
		lw := mermaidDrawTextWidth(line)
		pt.Text(rect.X+(rect.W-lw)/2, startY+float32(i)*lineH, line, 12, p.Text)
	}
}

func drawMermaidEdge(pt *ui.Painter, x0, y0, x1, y1 float32, dotted, arrow bool, color ui.Color) {
	if dotted {
		drawDashedLine(pt, x0, y0, x1, y1, color)
	} else {
		pt.Line(x0, y0, x1, y1, 1.2, color)
	}
	if !arrow {
		return
	}
	ang := math.Atan2(float64(y1-y0), float64(x1-x0))
	const size = 7.0
	for _, delta := range []float64{math.Pi * 5 / 6, -math.Pi * 5 / 6} {
		ax := x1 + float32(math.Cos(ang+delta)*size)
		ay := y1 + float32(math.Sin(ang+delta)*size)
		pt.Line(x1, y1, ax, ay, 1.2, color)
	}
}

func drawDashedLine(pt *ui.Painter, x0, y0, x1, y1 float32, color ui.Color) {
	dx, dy := x1-x0, y1-y0
	length := float32(math.Hypot(float64(dx), float64(dy)))
	if length <= 0 {
		return
	}
	ux, uy := dx/length, dy/length
	for d := float32(0); d < length; d += 9 {
		end := min(d+5, length)
		pt.Line(x0+ux*d, y0+uy*d, x0+ux*end, y0+uy*end, 1.2, color)
	}
}

func drawMermaidSequence(pt *ui.Painter, r ui.Rect, p uiPalette, seq *mermaidSequence) {
	if seq == nil {
		return
	}
	top := float32(16)
	boxH := float32(30)
	lastY := float32(0)
	for _, m := range seq.Messages {
		lastY = max(lastY, m.Y)
	}
	bottomY := r.Y + lastY + 26
	for _, participant := range seq.Participants {
		x := r.X + participant.X
		rect := ui.Rect{X: x, Y: r.Y + top, W: participant.W, H: boxH}
		pt.Fill(rect, p.SurfaceRaised, 7)
		pt.Stroke(rect, p.BorderStrong, 7, 1)
		lw := mermaidDrawTextWidth(participant.Label)
		pt.Text(rect.X+(rect.W-lw)/2, rect.Y+8, participant.Label, 12, p.Text)
		drawDashedLine(pt, x+participant.W/2, r.Y+top+boxH, x+participant.W/2, bottomY, p.Border.Alpha(0.8))
		rect2 := ui.Rect{X: x, Y: bottomY, W: participant.W, H: boxH}
		pt.Fill(rect2, p.SurfaceRaised, 7)
		pt.Stroke(rect2, p.BorderStrong, 7, 1)
		pt.Text(rect2.X+(rect2.W-lw)/2, rect2.Y+8, participant.Label, 12, p.Text)
	}
	for _, m := range seq.Messages {
		from := mermaidParticipantByID(seq, m.From)
		to := mermaidParticipantByID(seq, m.To)
		if from == nil || to == nil {
			continue
		}
		y := r.Y + m.Y
		x0 := r.X + from.X + from.W/2
		x1 := r.X + to.X + to.W/2
		drawMermaidEdge(pt, x0, y, x1, y, m.Dotted, true, p.Muted)
		if m.Text != "" {
			lw := mermaidDrawTextWidth(m.Text)
			mx := (x0 + x1) / 2
			pt.Fill(ui.Rect{X: mx - lw/2 - 4, Y: y - 15, W: lw + 8, H: 14}, p.SurfaceSubtle, 3)
			pt.Text(mx-lw/2, y-15, m.Text, 10, p.Text)
		}
	}
}

// mermaidDrawTextWidth approximates the width Painter.Text takes, for
// positions computed before painting. It matches the 12 DIP diagram text.
func mermaidDrawTextWidth(s string) float32 {
	var w float32
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) ||
			unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
			w += 12
		} else {
			w += 6.6
		}
	}
	return w
}
