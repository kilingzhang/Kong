package answerui

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"kong/internal/genui"
)

// Node is one component of a rendered block, or a run of text.
type Node struct {
	// Type names the component; empty for text.
	Type string
	// Text is a text node's text.
	Text  string
	Props map[string]any
	// Children are the component's children, text runs included.
	Children []Node

	// block is a data component as the block render_ui drew, read once
	// when the tree is decoded; nil when its attributes do not make one.
	block *genui.UIBlock
}

// Block is a data component (Metric, Metrics, Chart, Table, List,
// Comparison, Callout, Actions) as the block Kong draws it with: its
// attributes read, checked and clamped as a saved card's are. It is nil for
// other components and for one whose attributes are still missing, as while
// it streams in.
func (n *Node) Block() *genui.UIBlock { return n.block }

// IsText reports whether the node is a run of text.
func (n *Node) IsText() bool { return n.Type == "" }

// Key is the identity the block gave the node among its siblings, if any.
func (n *Node) Key() string {
	if v, ok := n.Props["key"]; ok {
		return n.str(v)
	}
	return ""
}

func (n *Node) str(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case nil:
		return ""
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

// String returns attribute name as text: a number or a flag as written.
func (n *Node) String(name string) string { return n.str(n.Props[name]) }

// Bool returns attribute name as a flag: true, "true", or a non-zero number.
func (n *Node) Bool(name string) bool {
	switch v := n.Props[name].(type) {
	case bool:
		return v
	case string:
		return v == "true"
	case float64:
		return v != 0
	}
	return false
}

// Number returns attribute name as a number, and whether it is one.
func (n *Node) Number(name string) (float64, bool) {
	switch v := n.Props[name].(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}

// Has reports whether attribute name is set.
func (n *Node) Has(name string) bool {
	_, ok := n.Props[name]
	return ok
}

// Handler returns the event handler attribute name holds, as the id the
// session dispatches it by.
func (n *Node) Handler(name string) (int, bool) {
	m, ok := n.Props[name].(map[string]any)
	if !ok {
		return 0, false
	}
	id, ok := m["$fn"].(float64)
	if !ok || id < 0 || id != math.Trunc(id) {
		return 0, false
	}
	return int(id), true
}

// TextContent is the text of the node and its descendants, joined.
func (n *Node) TextContent() string {
	if n.IsText() {
		return n.Text
	}
	var b strings.Builder
	for i := range n.Children {
		b.WriteString(n.Children[i].TextContent())
	}
	return b.String()
}

// Known reports whether the node is text or a built-in component.
func (n *Node) Known() bool {
	if n.IsText() {
		return true
	}
	_, ok := Lookup(n.Type)
	return ok
}

// Render is what one run of a block produced.
type Render struct {
	Nodes []Node
	// Truncated tells that the tree passed MaxNodes or MaxDepth and lost
	// what lay beyond.
	Truncated bool
	// Dirty tells that the run changed state (an effect set it), so the
	// block renders again.
	Dirty bool
}

// decodeRender reads the JSON a block's __render returns.
func decodeRender(raw string) (*Render, error) {
	var payload struct {
		Nodes []any `json:"nodes"`
		Dirty bool  `json:"dirty"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, fmt.Errorf("answerui: render output: %w", err)
	}
	d := &treeDecoder{}
	nodes := d.nodes(payload.Nodes, 1)
	return &Render{Nodes: nodes, Truncated: d.truncated, Dirty: payload.Dirty}, nil
}

type treeDecoder struct {
	count     int
	truncated bool
}

func (d *treeDecoder) nodes(list []any, depth int) []Node {
	if depth > MaxDepth {
		if len(list) > 0 {
			d.truncated = true
		}
		return nil
	}
	out := make([]Node, 0, len(list))
	for _, item := range list {
		if d.count >= MaxNodes {
			d.truncated = true
			break
		}
		switch v := item.(type) {
		case string:
			d.count++
			out = append(out, Node{Text: v})
		case map[string]any:
			typ, _ := v["t"].(string)
			if typ == "" {
				continue
			}
			d.count++
			props, _ := v["p"].(map[string]any)
			kids, _ := v["c"].([]any)
			node := Node{Type: typ, Props: props}
			node.Children = d.nodes(kids, depth+1)
			node.block = dataBlock(&node)
			out = append(out, node)
		}
	}
	return out
}

// Alike reports whether n and o are the same component with the same
// attributes, but for those of except and for which handlers its events have:
// only that they have one. What the two hold is not looked at.
func (n *Node) Alike(o *Node, except ...string) bool {
	if n.Type != o.Type || n.Text != o.Text || len(n.Props) != len(o.Props) {
		return false
	}
	for name, v := range n.Props {
		w, ok := o.Props[name]
		if !ok {
			return false
		}
		if slices.Contains(except, name) {
			continue
		}
		_, nh := n.Handler(name)
		_, oh := o.Handler(name)
		if nh != oh || !nh && !reflect.DeepEqual(v, w) {
			return false
		}
	}
	return true
}

// SameAs is Alike for the two and all they hold.
func (n *Node) SameAs(o *Node, except ...string) bool {
	return n == o || n.Alike(o, except...) &&
		slices.EqualFunc(n.Children, o.Children, func(a, b Node) bool { return a.SameAs(&b) })
}
