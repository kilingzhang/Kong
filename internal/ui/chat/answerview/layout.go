package answerview

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func alignOf(name string, def s.Alignment) s.Alignment {
	switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "flex-") {
	case "start", "top", "left":
		return s.Start
	case "center", "middle":
		return s.Center
	case "end", "bottom", "right":
		return s.End
	case "stretch":
		return s.Stretch
	case "between", "space-between":
		return s.SpaceBetween
	case "around", "space-around", "space-evenly":
		return s.SpaceAround
	}
	return def
}

func (d part) stack() {
	inner := d.within(d.Width)
	switch a := alignOf(d.n.String("align"), s.Start); a {
	case s.Center, s.End:
		inner.align = a
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapOf(d.n, "gap", 10)), s.Align(alignOf(d.n.String("align"), s.Stretch))).
		Children(func() { drawChildren(inner, d.children, d.name, d.depth+1) })
}

// isBlock reports whether a component takes the width it is given, as layout
// and data components do, rather than sizing to its content.
func isBlock(kind string) bool {
	switch kind {
	case "Stack", "Box", "Grid", "Card", "Metric", "Metrics", "Chart", "Table", "List", "Comparison",
		"Callout", "Image", "Input", "TextArea", "Slider", "Tabs":
		return true
	}
	return false
}

// row lays its children side by side. Blocks among them share the width
// equally; content sizes to itself; the row wraps when its children do not
// fit, so a phone stacks what a wide window lines up.
func (d part) row() {
	type held struct {
		blocks  int
		metrics bool // nothing but them
	}
	live.From(func() held {
		h := held{}
		all, metrics := d.children(), 0
		for i := range all {
			if isBlock(all[i].Type) {
				h.blocks++
			}
			if all[i].Type == "Metric" {
				metrics++
			}
		}
		h.metrics = metrics > 0 && metrics == len(all)
		return h
	}, func(h held) {
		if h.metrics {
			drawMetricRun(d.View, d.children)
			return
		}
		gap, align := gapOf(d.n, "gap", 8), s.Center
		if h.blocks > 0 {
			align = s.Stretch
		}
		// One block beside content takes the room the content leaves, as a
		// message beside its avatar; several share the row and wrap.
		wrap := d.n.String("wrap") != "false" && h.blocks != 1
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gap), s.Wrap(wrap),
			s.Align(alignOf(d.n.String("align"), align)), s.Justify(alignOf(d.n.String("justify"), d.align))).
			Children(func() { d.cells(h.blocks, gap) })
	})
}

// cells draws what a row holds, blocks of it being blocks.
func (d part) cells(blocks int, gap float32) {
	// A block keeps at least this much room before the row wraps it.
	least := d.fs(170)
	// The share of a block is a guess until its cell is laid out.
	share := func() float32 {
		w := d.Width()
		if blocks == 1 {
			return w
		}
		abreast := max(1, min(blocks, int((w+gap)/(least+gap))))
		return (w - gap*float32(abreast-1)) / float32(abreast)
	}
	inner := d.within(d.Width)
	inner.inRow = true
	eachChild(d.children, d.name, false, func(ch child, now func() []answerui.Node) {
		draw := func(v View) { drawNode(v, ch, now, d.depth+1) }
		switch {
		case isBlock(ch.kind):
			room := s.Of(s.Basis(least), s.MinWidth(func() float32 { return min(least, d.Width()) }))
			if blocks == 1 {
				room = s.Of(s.Basis(0), s.MinWidth(0))
			}
			ui.Column().Style(s.Grow(1), room).Children(func() {
				cell, v := kit.Space(), inner
				v.Width = func() float32 {
					if w := cell().Width; w > 0 {
						return w
					}
					return share()
				}
				draw(v)
			})
		case ch.kind == "Text" || ch.kind == "":
			ui.Column().Style(s.Shrink(1), s.MinWidth(0)).Children(func() { draw(inner) })
		default:
			draw(inner)
		}
	})
}

func (d part) grid() {
	gap := gapOf(d.n, "gap", 10)
	cols := func() int {
		width := d.Width()
		if f, ok := d.n.Number("columns"); ok && f >= 1 {
			// A fixed count still drops on narrow widths, so cells stay
			// readable.
			return min(int(min(f, 12)), max(1, int((width+gap)/(d.fs(140)+gap))))
		}
		least := d.fs(160)
		if f, ok := d.n.Number("minWidth"); ok && f > 0 {
			least = float32(f)
		}
		return max(1, gridColumns(width, least, gap, len(d.children())))
	}
	cell := d.within(func() float32 {
		n := float32(cols())
		return (d.Width() - gap*(n-1)) / n
	})
	ui.Box().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gap), s.Columns(func() s.TrackList { return s.Repeat(cols(), s.Fr(1)) })).Children(func() {
		eachChild(d.children, d.name, false, func(ch child, now func() []answerui.Node) {
			ui.Column().Style(s.MinWidth(0)).Children(func() { drawNode(cell, ch, now, d.depth+1) })
		})
	})
}

// tile is the soft fill of a tile on the card.
func (v View) tile() s.Color {
	if v.T.Dark {
		return v.P.Text.Alpha(0.055)
	}
	return v.P.Text.Alpha(0.035)
}

// box draws a tile holding its children: a soft fill by default, outlined or
// tinted by its variant and tone, and pressable with onPress.
func (d part) box() {
	pad := gapOf(d.n, "padding", 12)
	fill, border, line := d.tile(), d.Tones.CardBorder, float32(0.5)
	if tone := normalizeTone(d.n.String("tone")); tone != "neutral" {
		col := d.tone(tone)
		fill, border = col.Alpha(0.07), col.Alpha(0.3)
	}
	switch d.n.String("variant") {
	case "outline":
		fill = s.Transparent
	case "plain":
		fill, line = s.Transparent, 0
	case "selected":
		fill, border, line = d.P.Accent.Alpha(0.07), d.P.Accent.Alpha(0.65), 1
	}
	var box ui.Element
	if _, ok := d.n.Handler("onPress"); ok && d.Dispatch != nil {
		box = ui.ButtonBase().Label(strings.TrimSpace(d.n.String("label"))).OnClick(func() {
			kit.PlayTouchHapticSelection()
			d.dispatch("onPress", nil)
		})
		box.Style(s.Direction(s.Vertical), s.Justify(s.Start),
			kit.Hovered(s.Background(fill.Over(d.P.Text.Alpha(0.03)))), s.Pressed(s.Background(fill.Over(d.P.Text.Alpha(0.06)))))
	} else {
		box = ui.Column()
	}
	box.Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(pad), s.Radius(10), s.Gap(gapOf(d.n, "gap", 6)), s.Align(s.Stretch),
		s.Background(fill), s.BorderWidth(line), s.BorderColor(border))
	inner := d.within(func() float32 { return d.Width() - 2*(pad+line) })
	box.Children(func() { drawChildren(inner, d.children, d.name, d.depth+1) })
}

func (d part) spacer() {
	if d.n.Has("size") {
		size := gapOf(d.n, "size", 10)
		ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
		return
	}
	ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(1))
}

// card draws a Card as the conversation's other cards look: a framed surface
// with a header. Full screen it is the viewer's content, so it draws its
// children without the frame.
func (d part) card() {
	if d.Fullscreen {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(18)).Children(func() {
			drawChildren(d.View, d.children, d.name, d.depth+1)
		})
		return
	}
	title, subtitle := strings.TrimSpace(d.n.String("title")), strings.TrimSpace(d.n.String("subtitle"))
	var open func()
	if d.OnFullscreen != nil {
		open = func() { d.OnFullscreen(d.name) }
	}
	const line = 0.5
	pad := func() float32 {
		if d.compact() {
			return 12
		}
		return 14
	}
	inner := d.within(func() float32 { return d.Width() - 2*(pad()+line) })
	inner.Surface = d.Tones.CardBg.Over(d.Surface)
	// A long table or list inside shows whole in this card full screen.
	inner.OnShowAll = open
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(12), s.BorderWidth(line), s.BorderColor(d.Tones.CardBorder),
		s.Background(d.Tones.CardBg), s.Overflow(s.Clip)).Children(func() {
		if title != "" || subtitle != "" || open != nil {
			d.Host.CardHeader(d.key("-hdr"), title, subtitle, open)
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(d.Tones.CardBorder))
		}
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(pad), s.Gap(14)).Children(func() {
			drawChildren(inner, d.children, d.name, d.depth+1)
		})
	})
}
