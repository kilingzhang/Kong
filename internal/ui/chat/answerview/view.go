// Package answerview draws an answer UI block natively: the component tree
// an answerui session renders, or an old render_ui card read into one. Every
// component looks right with no attributes set; Kong picks sizes, spacing and
// colors from the conversation's theme and text size, and narrow widths take
// their own layouts. See docs/specs/answer-ui.md.
package answerview

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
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
	// Invalidate draws the windows again.
	Invalidate()
	HapticSelection(c *ui.Context)
	HapticSuccess(c *ui.Context)
	// ControlSize is a control's height for base, larger for fingers.
	ControlSize(c *ui.Context, base float32) float32
	// GlideAnim is how a sideways scroll to a tab glides.
	GlideAnim() ui.Animation
	// MotionDisabled tells the person asked for less motion.
	MotionDisabled(c *ui.Context) bool
	// FollowUp puts prompt in the conversation's composer.
	FollowUp(prompt string)
	// CardHeader draws a Card's header as the conversation's other cards
	// have it: its title, subtitle, and the button opening it full screen
	// when onFullscreen is set.
	CardHeader(c *ui.Context, key, title, subtitle string, onFullscreen func())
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
	Width float32
	// Fullscreen lays the components out for the full screen viewer:
	// whole tables and lists, larger figures, cards without their frame.
	Fullscreen bool
	// Touch sizes controls for fingers.
	Touch bool
	// Streaming tells the block is still coming in: text holds back
	// emphasis whose closing marker has not come yet.
	Streaming bool
	// PlotHeight overrides the height of chart plots; 0 picks one from Width.
	PlotHeight float32
	// Surface is the opaque color the components sit on, for parts that
	// must hide what scrolls under them.
	Surface ui.Color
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
	// Warn, when set, hears of what the block could not show whole, such
	// as a value cut short at this width; a preview reports it.
	Warn func(string)
	// Pictures, when set, hears of every picture drawn: whether it came,
	// and what went wrong; a preview waits for them, and they do not fade.
	Pictures func(src string, came bool, err error)

	// inRow tells the component sits in a Row, where it keeps the row's
	// height; elsewhere one sized by its content sits at the start.
	inRow bool
	// align is where a Stack puts components sized by their content, and
	// text: at the start unless it says otherwise.
	align ui.Align
}

func (v View) compact() bool { return v.Width < compactWidth }

// inline places a component sized by its content: at the start of a column,
// or where its Stack aligns it, rather than stretched across it.
func (v View) inline(el ui.Element) ui.Element {
	if !v.inRow {
		el.AlignSelf(v.align)
	}
	return el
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
func (v View) within(width float32) View {
	v.Width, v.align = max(1, width), ui.Start
	return v
}

// blockKeys name one component: State keys its interactive state, shared by
// the card and the full screen viewer; Elem keys its elements, which differ
// between the two.
type blockKeys struct {
	State string
	Elem  string
}

func (k blockKeys) el(suffix string) string { return k.Elem + suffix }

// Draw draws a block's top-level nodes, one under another.
func Draw(c *ui.Context, v View, nodes []answerui.Node) {
	if v.State == nil {
		v.State = &State{}
	}
	drawChildren(c, v, nodes, "n", 0)
}

// DrawCardBody draws the children of the Card at path, as the full screen
// viewer shows it: without its frame, whose title the viewer shows.
func DrawCardBody(c *ui.Context, v View, nodes []answerui.Node, path string) {
	n, state := find(nodes, "n", path)
	if n == nil {
		return
	}
	if v.State == nil {
		v.State = &State{}
	}
	ui.Column(c.Key(v.KeyPfx + "-" + state + "-fs")).FillWidth().MinWidth(0).Gap(18).Children(func() {
		drawChildren(c, v, n.Children, state, 1)
	})
}

// CardAt returns the Card at path, as OnFullscreen names it.
func CardAt(nodes []answerui.Node, path string) *answerui.Node {
	n, _ := find(nodes, "n", path)
	return n
}

func find(nodes []answerui.Node, prefix, path string) (*answerui.Node, string) {
	for i := range nodes {
		state := childState(prefix, &nodes[i], i)
		if state == path {
			return &nodes[i], state
		}
		if strings.HasPrefix(path, state+".") {
			return find(nodes[i].Children, state, path)
		}
	}
	return nil, ""
}

// childState is a node's identity: its key when it has one, else its place.
func childState(prefix string, n *answerui.Node, i int) string {
	if k := n.Key(); k != "" {
		return prefix + ".k" + k
	}
	return fmt.Sprintf("%s.%d", prefix, i)
}

// drawChildren draws siblings in order. A run of Metric siblings shares one
// row of tiles, as a Metrics does.
func drawChildren(c *ui.Context, v View, nodes []answerui.Node, prefix string, depth int) {
	if depth > maxDrawDepth {
		return
	}
	v.inRow = false
	for i := 0; i < len(nodes); i++ {
		n := &nodes[i]
		state := childState(prefix, n, i)
		keys := blockKeys{State: state, Elem: v.KeyPfx + "-" + state}
		if n.Type == "Metric" {
			j := i
			var run []answerui.Node
			for ; j < len(nodes) && nodes[j].Type == "Metric"; j++ {
				run = append(run, nodes[j])
			}
			drawMetricRun(c, v, keys, run)
			i = j - 1
			continue
		}
		drawNode(c, v, n, keys, depth)
	}
}

func drawNode(c *ui.Context, v View, n *answerui.Node, keys blockKeys, depth int) {
	if n.IsText() {
		drawTextRun(c, v, keys, n.Text)
		return
	}
	if blk := n.Block(); blk != nil {
		switch n.Type {
		case "Metrics":
			drawMetricsBlock(c, v, keys, *blk)
		case "Chart":
			drawChartBlock(c, v, keys, *blk)
		case "Table":
			drawTableBlock(c, v, keys, *blk)
		case "List":
			drawListBlock(c, v, keys, *blk)
		case "Comparison":
			drawComparisonBlock(c, v, keys, *blk)
		case "Callout":
			drawCallout(c, v, n, keys, *blk, depth)
		case "Actions":
			drawActionsBlock(c, v, keys, *blk)
		}
		return
	}
	switch n.Type {
	case "Stack":
		drawStack(c, v, n, keys, depth)
	case "Row":
		drawRow(c, v, n, keys, depth)
	case "Grid":
		drawGrid(c, v, n, keys, depth)
	case "Box":
		drawBox(c, v, n, keys, depth)
	case "Divider":
		ui.Box(c.Key(keys.el("-div"))).FillWidth().Height(1).Background(v.Tones.CardBorder)
	case "Spacer":
		drawSpacer(c, v, n, keys)
	case "Card":
		drawCard(c, v, n, keys, depth)
	case "Text":
		drawText(c, v, n, keys)
	case "Badge":
		drawBadge(c, v, keys, n.TextContent(), n.String("tone"))
	case "Avatar":
		drawAvatar(c, v, n, keys)
	case "Icon":
		drawIcon(c, v, n, keys)
	case "Image":
		drawImage(c, v, n, keys)
	case "Link":
		drawLink(c, v, n, keys)
	case "Code":
		drawCode(c, v, n, keys)
	case "Button":
		drawButton(c, v, n, keys)
	case "Input":
		drawInput(c, v, n, keys, false)
	case "TextArea":
		drawInput(c, v, n, keys, true)
	case "Select":
		drawSelect(c, v, n, keys)
	case "Toggle", "Checkbox":
		drawToggle(c, v, n, keys)
	case "Slider":
		drawSlider(c, v, n, keys)
	case "Tabs":
		drawTabs(c, v, n, keys, depth)
	case "Segmented":
		drawSegmented(c, v, n, keys)
	case "Metrics", "Chart", "Table", "List", "Comparison", "Callout", "Actions", "ListItem", "Tab", "Option":
		// A data component whose attributes are not all there yet, as
		// while it streams in, or a part outside its parent: nothing yet.
	default:
		// A tag Kong does not know shows what it holds.
		drawStack(c, v, n, keys, depth)
	}
}

// dispatch runs the node's handler for event with arg, if it has one.
func dispatch(v View, n *answerui.Node, event string, arg any) bool {
	id, ok := n.Handler(event)
	if !ok || v.Dispatch == nil {
		return false
	}
	v.Dispatch(id, arg)
	return true
}
