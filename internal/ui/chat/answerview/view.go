// Package answerview draws an answer UI block natively: the component tree
// an answerui session renders, or an old render_ui card read into one. Every
// component looks right with no attributes set; Kong picks sizes, spacing and
// colors from the conversation's theme and text size, and narrow widths take
// their own layouts. See docs/specs/answer-ui.md.
package answerview

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/netimage"

	"kong/internal/genui"
	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	// compactWidth is the content width below which components take their
	// narrow layouts: a phone's answer column, or a narrow split.
	compactWidth = 420
	// inlineRows is how many rows of a long table or list a card in the
	// conversation shows; the rest are a tap away in full screen.
	inlineRows = 8
	// inlineRowLimit is the longest table or list a card shows whole in
	// the conversation.
	inlineRowLimit = 10
	// maxDrawDepth bounds how deep drawing goes, past what a block's tree
	// is already cut to.
	maxDrawDepth = answerui.MaxDepth + 2
)

// Host is what drawing needs from the app.
type Host interface {
	// Invalidate draws the windows again, from any goroutine.
	Invalidate()
	// FollowUp puts prompt in the conversation's composer.
	FollowUp(prompt string)
	// CardHeader draws a Card's header as the conversation's other cards
	// have it: its title, subtitle, and the button opening it full screen
	// when onFullscreen is set.
	CardHeader(key, title, subtitle string, onFullscreen func())
}

// View is how one block draws: its theme, its room, and where its events go.
type View struct {
	Host  Host
	State *State
	T     *ui.Theme
	P     kit.Palette
	Tones kit.AgentTones
	Tx    locales.Messages
	// MdOpts is the conversation's Markdown, which text with links or
	// blocks of Markdown renders with.
	MdOpts *markdown.Options
	// Width is the content width the components share, in DIPs.
	Width func() float32
	// Fullscreen lays the components out for the full screen viewer:
	// whole tables and lists, larger figures, cards without their frame.
	Fullscreen bool
	// Touch sizes controls for fingers.
	Touch bool
	// Streaming tells the block is still coming in: text holds back
	// emphasis whose closing marker has not come yet.
	Streaming func() bool
	// PlotHeight is the height of chart plots; 0, as without it, picks one
	// from Width.
	PlotHeight func() float32
	// Surface is the opaque color the components sit on, for parts that
	// must hide what scrolls under them.
	Surface s.Color
	// Scale sizes text with the conversation's text size; 0 is 1.
	Scale  float32
	KeyPfx string
	// OnShowAll opens the block full screen, where long tables and lists
	// show whole; nil in the viewer itself.
	OnShowAll func()
	// OnFullscreen opens the Card at path full screen; nil hides the
	// button.
	OnFullscreen func(path string)
	// Dispatch runs the block's event handler id with the value a control
	// changed to (nil for a press). Nil for a card without a program, as
	// an old saved one: its controls keep their own state.
	Dispatch func(id int, arg any)
	// Warn, when set, hears of what the block cannot show whole, such as a
	// value cut short at this width, and with on false once it does or is
	// gone; a preview reports it.
	Warn func(what string, on bool)
	// Pictures, when set, hears of every picture drawn, how it is, and nil
	// once it is gone; a preview waits for them, and they do not fade.
	Pictures func(src string, now *netimage.Picture)

	// inRow tells the component sits in a Row, where it keeps the row's
	// height; elsewhere one sized by its content sits at the start.
	inRow bool
	// align is where a Stack puts components sized by their content, and
	// text: at the start unless it says otherwise.
	align s.Alignment
}

func (v View) compact() bool { return v.Width() < compactWidth }

// place is where a component sized by its content sits: at the start of a
// column, or where its Stack aligns it, rather than stretched across it.
func (v View) place() s.Attr {
	if v.inRow {
		return s.Of()
	}
	return s.AlignSelf(v.align)
}

// fs is a text size at the conversation's text size: a block reads as large
// as the answer around it.
func (v View) fs(size float32) float32 {
	if v.Scale <= 0 {
		return size
	}
	return size * v.Scale
}

// within is the view for content inside a box width wide, which aligns its
// own.
func (v View) within(width func() float32) View {
	v.Width, v.align = func() float32 { return max(1, width()) }, s.Start
	return v
}

func (v View) ready() View {
	if v.State == nil {
		v.State = &State{}
	}
	live.Else(&v.Streaming, false)
	live.Else(&v.PlotHeight, 0)
	v.align = s.Start
	return v
}

// Draw draws a block's top-level nodes, one under another.
func Draw(v View, nodes func() []answerui.Node) {
	drawChildren(v.ready(), live.Of(nodes), "n", 0)
}

// DrawCardBody draws the children of the Card at path, as the full screen
// viewer shows it: without its frame, whose title the viewer shows.
func DrawCardBody(v View, nodes func() []answerui.Node, path string) {
	var card *answerui.Node
	body := live.Of(func() []answerui.Node {
		// One that is gone still shows what it held.
		if n := CardAt(nodes(), path); n != nil {
			card = n
		}
		if card == nil {
			return nil
		}
		return card.Children
	})
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(18)).Children(func() {
		drawChildren(v.ready(), body, path, 1)
	})
}

// CardAt returns the Card at path, as OnFullscreen names it.
func CardAt(nodes []answerui.Node, path string) *answerui.Node { return find(nodes, "n", path) }

func find(nodes []answerui.Node, prefix, path string) *answerui.Node {
	for i := range nodes {
		name := childName(prefix, &nodes[i], i)
		if name == path {
			return &nodes[i]
		}
		if strings.HasPrefix(path, name+".") {
			return find(nodes[i].Children, name, path)
		}
	}
	return nil
}

// childName is a node's identity: its key when it has one, else its place.
func childName(prefix string, n *answerui.Node, i int) string {
	if k := n.Key(); k != "" {
		return prefix + ".k" + k
	}
	return fmt.Sprintf("%s.%d", prefix, i)
}

// child is one of the components another holds, for as long as it is the
// same kind of one.
type child struct {
	// id tells it from the others, also from one of the same name.
	id, name, kind string
}

// spot is where a child is among the nodes: the i-th, or the first of n
// Metrics side by side.
type spot struct {
	child
	i, n int
}

func spots(nodes []answerui.Node, prefix string, runs bool) []spot {
	out := make([]spot, 0, len(nodes))
	taken := make(map[string]bool, len(nodes))
	for i := 0; i < len(nodes); i++ {
		at := spot{i: i, n: 1}
		at.name, at.kind = childName(prefix, &nodes[i], i), nodes[i].Type
		for at.id = at.name; taken[at.id]; {
			at.id += "'"
		}
		taken[at.id] = true
		for runs && at.kind == "Metric" && i+1 < len(nodes) && nodes[i+1].Type == "Metric" {
			at.n++
			i++
		}
		out = append(out, at)
	}
	return out
}

// eachChild draws every one of nodes with draw, which gets the child and what
// tells its nodes as they are now: one, or with runs the Metrics side by side.
func eachChild(nodes func() []answerui.Node, prefix string, runs bool, draw func(ch child, now func() []answerui.Node)) {
	live.Each(func() []spot { return spots(nodes(), prefix, runs) }, func(at spot) child { return at.child }, func(ch child, at func() spot) {
		var last []answerui.Node
		draw(ch, func() []answerui.Node {
			// As a node leaves the block, what draws it may still ask once.
			if at, all := at(), nodes(); at.i+at.n <= len(all) {
				last = all[at.i : at.i+at.n]
			}
			return last
		})
	})
}

// drawChildren draws siblings in order. A run of Metric siblings shares one
// row of tiles, as a Metrics does.
func drawChildren(v View, nodes func() []answerui.Node, prefix string, depth int) {
	if depth > maxDrawDepth {
		return
	}
	v.inRow = false
	eachChild(nodes, prefix, true, func(ch child, now func() []answerui.Node) {
		if ch.kind == "Metric" {
			drawMetricRun(v, now)
			return
		}
		drawNode(v, ch, now, depth)
	})
}

// part is one component as it is drawn: the look it was made with is n's, and
// now tells what it is by now, for its handlers and for what it holds.
type part struct {
	View
	n     *answerui.Node
	now   func() *answerui.Node
	name  string
	depth int
}

// key names one of a part's elements in the window.
func (d part) key(suffix string) string { return d.KeyPfx + "-" + d.name + suffix }

func (d part) children() []answerui.Node { return d.now().Children }

// dispatch runs the node's handler for event with arg, if it has one.
func (d part) dispatch(event string, arg any) bool {
	id, ok := d.now().Handler(event)
	if !ok || d.Dispatch == nil {
		return false
	}
	d.Dispatch(id, arg)
	return true
}

// shown is the attribute a control shows and changes by itself: the control
// is not made anew for it.
func shown(kind string) string {
	switch kind {
	case "Input", "TextArea", "Select", "Slider", "Tabs", "Segmented":
		return "value"
	case "Toggle", "Checkbox":
		return "checked"
	}
	return ""
}

// holds reports whether components of this kind draw what they hold as parts
// of their own.
func holds(kind string) bool {
	switch kind {
	case "Stack", "Row", "Grid", "Box", "Card", "Tabs", "Callout":
		return true
	}
	_, known := answerui.Lookup(kind)
	return !known && kind != ""
}

// drawNode draws one component, anew only as its own look changes.
func drawNode(v View, ch child, nodes func() []answerui.Node, depth int) {
	now := func() *answerui.Node { return &nodes()[0] }
	same, own := (*answerui.Node).SameAs, shown(ch.kind)
	if holds(ch.kind) {
		same = (*answerui.Node).Alike
	}
	look := ui.NewMemoFunc(now, func(a, b *answerui.Node) bool { return same(a, b, own) })
	live.View(func() {
		part{View: v, n: live.Which(look.Get), now: now, name: ch.name, depth: depth}.draw()
	})
}

func (d part) draw() {
	if d.n.IsText() {
		if text := strings.TrimSpace(d.n.Text); text != "" {
			drawInline(d.View, text, textVariant(d.View, ""))
		}
		return
	}
	switch d.n.Type {
	case "Row":
		d.row()
	case "Grid":
		d.grid()
	case "Box":
		d.box()
	case "Divider":
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(d.Tones.CardBorder))
	case "Spacer":
		d.spacer()
	case "Card":
		d.card()
	case "Text":
		d.text()
	case "Badge":
		d.badge()
	case "Avatar":
		d.avatar()
	case "Icon":
		d.icon()
	case "Image":
		d.image()
	case "Link":
		d.link()
	case "Code":
		d.code()
	case "Button":
		d.button()
	case "Input", "TextArea":
		d.input()
	case "Select":
		d.choice()
	case "Toggle", "Checkbox":
		d.toggle()
	case "Slider":
		d.slider()
	case "Tabs":
		d.tabs()
	case "Segmented":
		d.segmented()
	case "Metric", "Metrics", "Chart", "Table", "List", "Comparison", "Callout", "Actions":
		// Without its attributes, as while it streams in: nothing yet.
		if blk := d.n.Block(); blk != nil {
			d.data(*blk)
		}
	case "ListItem", "Tab", "Option":
		// A part outside its parent.
	default:
		// A tag Kong does not know shows what it holds, as a Stack does.
		d.stack()
	}
}

// data draws a data component from its attributes as read.
func (d part) data(blk genui.UIBlock) {
	switch d.n.Type {
	case "Metric", "Metrics":
		drawMetrics(d.View, blk.Items)
	case "Chart":
		d.chart(blk)
	case "Table":
		d.table(blk)
	case "List":
		d.list(blk)
	case "Comparison":
		drawComparison(d.View, blk)
	case "Callout":
		d.callout(blk)
	case "Actions":
		drawActions(d.View, blk)
	}
}
