package answerui

import (
	"encoding/json"
	"strings"

	"kong/internal/genui"
)

// FromUISpec reads a card render_ui saved in an earlier conversation into
// the component tree: a Card holding the Data components that carry the
// same fields. Kong draws both through the same components.
func FromUISpec(spec *genui.UISpec) (*Render, error) {
	card := map[string]any{"t": "Card", "p": props("title", spec.Title, "subtitle", spec.Subtitle), "c": legacyBlocks(spec.Blocks)}
	raw, err := json.Marshal(map[string]any{"nodes": []any{card}})
	if err != nil {
		return nil, err
	}
	return decodeRender(string(raw))
}

func legacyBlocks(blocks []genui.UIBlock) []any {
	out := make([]any, 0, len(blocks))
	for i := range blocks {
		if n := legacyBlock(&blocks[i]); n != nil {
			out = append(out, n)
		}
	}
	return out
}

func legacyBlock(b *genui.UIBlock) map[string]any {
	node := func(t string, p map[string]any, c ...any) map[string]any {
		if c == nil {
			c = []any{}
		}
		return map[string]any{"t": t, "p": p, "c": c}
	}
	switch b.Type {
	case "metrics":
		return node("Metrics", props("items", b.Items))
	case "chart":
		return node("Chart", props("kind", b.Kind, "title", b.Title, "labels", b.Labels, "series", b.Series, "unit", b.Unit, "stacked", b.Stacked))
	case "table":
		return node("Table", props("title", b.Title, "columns", b.Columns, "rows", b.Rows, "sortable", b.Sortable))
	case "list":
		return node("List", props("variant", b.Variant, "title", b.Title, "items", b.Items))
	case "comparison":
		return node("Comparison", props("columns", b.Compare))
	case "tabs":
		tabs := make([]any, 0, len(b.Tabs))
		for i := range b.Tabs {
			tabs = append(tabs, node("Tab", props("title", b.Tabs[i].Label), legacyBlocks(b.Tabs[i].Blocks)...))
		}
		return node("Tabs", props(), tabs...)
	case "callout":
		var body []any
		if b.Body != "" {
			body = []any{b.Body}
		}
		return node("Callout", props("tone", b.Tone, "title", b.Title), body...)
	case "actions":
		return node("Actions", props("items", b.Items))
	case "text":
		return node("Text", props("muted", b.Muted), b.Text)
	case "divider":
		return node("Divider", props())
	}
	return nil
}

// props pairs names with values, leaving out empty ones as an attribute
// left unset.
func props(kv ...any) map[string]any {
	p := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		name := kv[i].(string)
		switch v := kv[i+1].(type) {
		case string:
			if v == "" {
				continue
			}
		case bool:
			if !v {
				continue
			}
		case nil:
			continue
		}
		p[name] = kv[i+1]
	}
	return p
}

// dataBlock reads a data component's attributes into the block that draws
// it. Attributes take what an author writes naturally: numbers where text
// goes, columns as names, a list's items as ListItem children, a callout's
// text as its children.
func dataBlock(n *Node) *genui.UIBlock {
	var b genui.UIBlock
	switch n.Type {
	case "Metric":
		b = genui.UIBlock{Type: "metrics"}
		if it := metricItem(n.Props); it.Value != "" {
			b.Items = append(b.Items, it)
		}
	case "Metrics":
		b = genui.UIBlock{Type: "metrics"}
		for _, it := range list(n.Props["items"]) {
			// A tile shows a value; one without is still coming.
			if mi := metricItem(obj(it)); mi.Value != "" {
				b.Items = append(b.Items, mi)
			}
		}
	case "Chart":
		b = genui.UIBlock{Type: "chart", Kind: n.String("kind"), Title: n.String("title"), Unit: n.String("unit"), Stacked: n.Bool("stacked")}
		for _, l := range list(n.Props["labels"]) {
			b.Labels = append(b.Labels, text(l))
		}
		series := list(n.Props["series"])
		if len(series) == 0 {
			// One series may be given as its values alone.
			if vals := numbers(n.Props["values"]); len(vals) > 0 {
				b.Series = []genui.UIChartSeries{{Name: n.String("title"), Values: vals}}
			}
		}
		for _, s := range series {
			m := obj(s)
			b.Series = append(b.Series, genui.UIChartSeries{Name: text(m["name"]), Tone: text(m["tone"]), Values: numbers(m["values"])})
		}
	case "Table":
		b = genui.UIBlock{Type: "table", Title: n.String("title"), Sortable: n.Bool("sortable")}
		for _, col := range list(n.Props["columns"]) {
			if m, ok := col.(map[string]any); ok {
				b.Columns = append(b.Columns, genui.UITableColumn{Label: text(m["label"]), Align: text(m["align"])})
				continue
			}
			b.Columns = append(b.Columns, genui.UITableColumn{Label: text(col)})
		}
		for _, row := range list(n.Props["rows"]) {
			cells := list(row)
			out := make([]string, len(cells))
			for i, cell := range cells {
				out[i] = text(cell)
			}
			b.Rows = append(b.Rows, out)
		}
	case "List":
		b = genui.UIBlock{Type: "list", Variant: n.String("variant"), Title: n.String("title")}
		for _, it := range list(n.Props["items"]) {
			b.Items = append(b.Items, listItem(obj(it), ""))
		}
		for i := range n.Children {
			if ch := &n.Children[i]; ch.Type == "ListItem" {
				b.Items = append(b.Items, listItem(ch.Props, strings.TrimSpace(ch.TextContent())))
			}
		}
	case "Comparison":
		b = genui.UIBlock{Type: "comparison"}
		for _, col := range list(n.Props["columns"]) {
			m := obj(col)
			cc := genui.UICompareColumn{Title: text(m["title"]), Badge: text(m["badge"]), Recommended: flag(m["recommended"])}
			for _, row := range list(m["rows"]) {
				r := obj(row)
				cc.Rows = append(cc.Rows, genui.UIKeyValue{Label: text(r["label"]), Value: text(r["value"])})
			}
			b.Compare = append(b.Compare, cc)
		}
	case "Callout":
		b = genui.UIBlock{Type: "callout", Tone: n.String("tone"), Title: n.String("title"), Body: strings.TrimSpace(n.TextContent())}
	case "Actions":
		b = genui.UIBlock{Type: "actions"}
		for _, it := range list(n.Props["items"]) {
			m := obj(it)
			style := text(m["style"])
			if style == "" {
				style = text(m["variant"])
			}
			copyText := text(m["copy"])
			if copyText == "" {
				copyText = text(m["copy_text"])
			}
			b.Items = append(b.Items, genui.UIBlockItem{Label: text(m["label"]), Style: style, Prompt: text(m["prompt"]), CopyText: copyText})
		}
	default:
		return nil
	}
	if genui.NormalizeUIBlock(&b) != nil {
		return nil
	}
	return &b
}

func metricItem(m map[string]any) genui.UIBlockItem {
	return genui.UIBlockItem{Label: text(m["label"]), Value: text(m["value"]), Delta: text(m["delta"]), Tone: text(m["tone"])}
}

func listItem(m map[string]any, body string) genui.UIBlockItem {
	title := text(m["title"])
	if title == "" {
		title = body
	}
	return genui.UIBlockItem{
		Title: title, Label: text(m["label"]), Subtitle: text(m["subtitle"]), Value: text(m["value"]),
		Badge: text(m["badge"]), Status: text(m["status"]), Tone: text(m["tone"]), Checked: flag(m["checked"]),
	}
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func text(v any) string {
	var n Node
	return n.str(v)
}

func flag(v any) bool {
	n := Node{Props: map[string]any{"v": v}}
	return n.Bool("v")
}

func numbers(v any) []float64 {
	var out []float64
	for _, x := range list(v) {
		n := Node{Props: map[string]any{"v": x}}
		if f, ok := n.Number("v"); ok {
			out = append(out, f)
		}
	}
	return out
}
