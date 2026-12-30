package answerview

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/genui/answerui"
)

// gapOf reads a gap or padding attribute: a number in DIPs, or none, xs,
// sm, md, lg, xl.
func gapOf(n *answerui.Node, name string, def float32) float32 {
	if f, ok := n.Number(name); ok && f >= 0 {
		return min(float32(f), 64)
	}
	switch n.String(name) {
	case "none", "0":
		return 0
	case "xs":
		return 4
	case "sm":
		return 6
	case "md":
		return 10
	case "lg":
		return 16
	case "xl":
		return 24
	}
	return def
}

// alignOf reads align and justify, in Kong's words or the CSS ones agents
// know (flex-start, space-between).
func alignOf(s string, def ui.Align) ui.Align {
	switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "flex-") {
	case "start", "top", "left":
		return ui.Start
	case "center", "middle":
		return ui.Center
	case "end", "bottom", "right":
		return ui.End
	case "stretch":
		return ui.Stretch
	case "between", "space-between":
		return ui.SpaceBetween
	case "around", "space-around", "space-evenly":
		return ui.SpaceAround
	}
	return def
}

// measured is the width an element had in the last frame, or the estimate
// for its first.
func measured(el ui.Element, estimate float32) float32 {
	if w := el.Bounds().W; w > 1 {
		return w
	}
	return estimate
}

func drawStack(c *ui.Context, v View, n *answerui.Node, keys blockKeys, depth int) {
	col := ui.Column(c.Key(keys.el("-stack"))).FillWidth().MinWidth(0).Gap(gapOf(n, "gap", 10))
	if a := n.String("align"); a != "" {
		col.AlignItems(alignOf(a, ui.Stretch))
	}
	inner := v.within(measured(col, v.Width))
	switch a := alignOf(n.String("align"), ui.Start); a {
	case ui.Center, ui.End:
		inner.align = a
	}
	col.Children(func() {
		drawChildren(c, inner, n.Children, keys.State, depth+1)
	})
}

// isBlock reports whether a node takes the width it is given, as layout
// and data components do, rather than sizing to its content.
func isBlock(n *answerui.Node) bool {
	switch n.Type {
	case "Stack", "Box", "Grid", "Card", "Metric", "Metrics", "Chart", "Table", "List", "Comparison",
		"Callout", "Image", "Input", "TextArea", "Slider", "Tabs":
		return true
	}
	return false
}

// drawRow lays its children side by side. Blocks among them share the
// width equally; content sizes to itself; the row wraps when its children
// do not fit, so a phone stacks what a wide window lines up.
func drawRow(c *ui.Context, v View, n *answerui.Node, keys blockKeys, depth int) {
	allMetrics := len(n.Children) > 0
	blocks := 0
	for i := range n.Children {
		ch := &n.Children[i]
		if ch.Type != "Metric" {
			allMetrics = false
		}
		if isBlock(ch) {
			blocks++
		}
	}
	if allMetrics {
		drawMetricRun(c, v, keys, n.Children)
		return
	}
	gap := gapOf(n, "gap", 8)
	row := ui.Row(c.Key(keys.el("-row"))).FillWidth().MinWidth(0).Gap(gap).
		AlignItems(alignOf(n.String("align"), ui.Center)).Justify(alignOf(n.String("justify"), v.align))
	// One block beside content takes the room the content leaves, as a
	// message beside its avatar; several share the row and wrap.
	if n.String("wrap") != "false" && blocks != 1 {
		row.Wrap()
	}
	if blocks > 0 {
		row.AlignItems(alignOf(n.String("align"), ui.Stretch))
	}
	width := measured(row, v.Width)
	// A block keeps at least this much room before the row wraps it.
	minBlock := v.fs(170)
	share := width
	if blocks > 0 {
		perRow := max(1, min(blocks, int((width+gap)/(minBlock+gap))))
		share = (width - gap*float32(perRow-1)) / float32(perRow)
	}
	v.inRow = true
	row.Children(func() {
		for i := range n.Children {
			ch := &n.Children[i]
			state := childState(keys.State, ch, i)
			chKeys := blockKeys{State: state, Elem: v.KeyPfx + "-" + state}
			if isBlock(ch) && blocks == 1 {
				ui.Column(c.Key(chKeys.el("-cell"))).Grow(1).Basis(0).MinWidth(0).Children(func() {
					drawNode(c, v.within(width), ch, chKeys, depth+1)
				})
				continue
			}
			if isBlock(ch) {
				ui.Column(c.Key(chKeys.el("-cell"))).Grow(1).Basis(minBlock).MinWidth(min(minBlock, width)).Children(func() {
					drawNode(c, v.within(share), ch, chKeys, depth+1)
				})
				continue
			}
			if ch.Type == "Text" || ch.IsText() {
				ui.Column(c.Key(chKeys.el("-cell"))).Shrink(1).MinWidth(0).Children(func() {
					drawNode(c, v.within(width), ch, chKeys, depth+1)
				})
				continue
			}
			drawNode(c, v.within(width), ch, chKeys, depth+1)
		}
	})
}

func drawGrid(c *ui.Context, v View, n *answerui.Node, keys blockKeys, depth int) {
	gap := gapOf(n, "gap", 10)
	grid := ui.Grid(c.Key(keys.el("-grid"))).FillWidth().MinWidth(0).Gap(gap)
	width := measured(grid, v.Width)
	cols := 0
	if f, ok := n.Number("columns"); ok && f >= 1 {
		cols = int(min(f, 12))
		// A fixed count still drops on narrow widths, so cells stay
		// readable.
		cols = min(cols, max(1, int((width+gap)/(v.fs(140)+gap))))
	} else {
		minW := v.fs(160)
		if f, ok := n.Number("minWidth"); ok && f > 0 {
			minW = float32(f)
		}
		cols = gridColumns(width, minW, gap, len(n.Children))
	}
	cols = max(1, cols)
	cell := (width - gap*float32(cols-1)) / float32(cols)
	grid.Columns(cols)
	grid.Children(func() {
		for i := range n.Children {
			ch := &n.Children[i]
			state := childState(keys.State, ch, i)
			chKeys := blockKeys{State: state, Elem: v.KeyPfx + "-" + state}
			ui.Column(c.Key(chKeys.el("-cell"))).MinWidth(0).Children(func() {
				drawNode(c, v.within(cell), ch, chKeys, depth+1)
			})
		}
	})
}

// drawBox draws a tile holding its children: a soft fill by default,
// outlined or tinted by its variant and tone, and pressable with onPress.
func drawBox(c *ui.Context, v View, n *answerui.Node, keys blockKeys, depth int) {
	pad := gapOf(n, "padding", 12)
	fill := v.P.Text.Alpha(0.035)
	if v.T != nil && v.T.Dark {
		fill = v.P.Text.Alpha(0.055)
	}
	border, borderW := v.Tones.CardBorder, float32(0.5)
	if tone := normalizeTone(n.String("tone")); tone != "neutral" {
		col := toneColor(v.T, v.P, tone)
		fill, border = col.Alpha(0.07), col.Alpha(0.3)
	}
	switch n.String("variant") {
	case "outline":
		fill = ui.Color{}
	case "plain":
		fill, borderW = ui.Color{}, 0
	case "selected":
		fill, border, borderW = v.P.Accent.Alpha(0.07), v.P.Accent.Alpha(0.65), 1
	}
	var box ui.Element
	if id, ok := n.Handler("onPress"); ok && v.Dispatch != nil {
		box = ui.ButtonBase(c.Key(keys.el("-box"))).Label(strings.TrimSpace(n.String("label")))
		switch {
		case box.Pressed():
			fill = fill.Over(v.P.Text.Alpha(0.06))
		case box.Hovered():
			fill = fill.Over(v.P.Text.Alpha(0.03))
		}
		box.OnClick(func() {
			v.Host.HapticSelection(c)
			v.Dispatch(id, nil)
		})
	} else {
		box = ui.Column(c.Key(keys.el("-box")))
	}
	box.FillWidth().MinWidth(0).Padding(pad).Radius(10).Gap(gapOf(n, "gap", 6)).AlignItems(ui.Stretch).Background(fill)
	if borderW > 0 {
		box.Border(borderW, border)
	}
	width := measured(box, v.Width) - 2*pad
	box.Children(func() {
		drawChildren(c, v.within(width), n.Children, keys.State, depth+1)
	})
}

func drawSpacer(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	if n.Has("size") {
		size := gapOf(n, "size", 10)
		ui.Box(c.Key(keys.el("-sp"))).Size(size, size).Shrink(0)
		return
	}
	ui.Box(c.Key(keys.el("-sp"))).Grow(1).Basis(0).MinWidth(0).MinHeight(1)
}

// drawCard draws a Card as the conversation's other cards look: a framed
// surface with a header. Full screen it is the viewer's content, so it
// draws its children without the frame.
func drawCard(c *ui.Context, v View, n *answerui.Node, keys blockKeys, depth int) {
	title, subtitle := strings.TrimSpace(n.String("title")), strings.TrimSpace(n.String("subtitle"))
	if v.Fullscreen {
		ui.Column(c.Key(keys.el("-card"))).FillWidth().MinWidth(0).Gap(18).Children(func() {
			drawChildren(c, v, n.Children, keys.State, depth+1)
		})
		return
	}
	var onFullscreen func()
	if v.OnFullscreen != nil {
		path := keys.State
		onFullscreen = func() { v.OnFullscreen(path) }
	}
	card := ui.Column(c.Key(keys.el("-card"))).FillWidth().MinWidth(0).
		Radius(12).Border(0.5, v.Tones.CardBorder).Background(v.Tones.CardBg).Clip()
	width := measured(card, v.Width)
	card.Children(func() {
		if title != "" || subtitle != "" || onFullscreen != nil {
			v.Host.CardHeader(c, keys.el("-hdr"), title, subtitle, onFullscreen)
			ui.Box(c).FillWidth().Height(1).Background(v.Tones.CardBorder)
		}
		pad := float32(14)
		if width < compactWidth {
			pad = 12
		}
		body := ui.Column(c.Key(keys.el("-body"))).FillWidth().MinWidth(0).Padding(pad).Gap(14)
		inner := v.within(width - 2*pad)
		inner.Surface = v.Tones.CardBg.Over(v.Surface)
		// A long table or list inside shows whole in this card full screen.
		inner.OnShowAll = onFullscreen
		body.Children(func() {
			drawChildren(c, inner, n.Children, keys.State, depth+1)
		})
	})
}
