package answerui

import (
	"sort"
	"strings"
)

// Kind groups components the way the guidance lists them.
type Kind string

const (
	KindLayout   Kind = "layout"
	KindContent  Kind = "content"
	KindControl  Kind = "control"
	KindData     Kind = "data"
	KindFrame    Kind = "frame"
	KindInternal Kind = "internal"
)

// Component describes one built-in component: its kind, and the attributes
// it reads, with the events among them.
type Component struct {
	Name  string
	Kind  Kind
	Attrs []string
	// Events are the attributes that take a function.
	Events []string
}

// Components are the built-in components a block can use. Every one looks
// right with no attributes set; Kong picks sizes, spacing and colors.
var Components = []Component{
	{Name: "Stack", Kind: KindLayout, Attrs: []string{"gap", "align"}},
	{Name: "Row", Kind: KindLayout, Attrs: []string{"gap", "align", "justify", "wrap"}},
	{Name: "Grid", Kind: KindLayout, Attrs: []string{"columns", "minWidth", "gap"}},
	{Name: "Box", Kind: KindLayout, Attrs: []string{"variant", "tone", "padding", "gap", "onPress"}, Events: []string{"onPress"}},
	{Name: "Divider", Kind: KindLayout},
	{Name: "Spacer", Kind: KindLayout, Attrs: []string{"size"}},

	{Name: "Text", Kind: KindContent, Attrs: []string{"variant", "muted", "tone", "align", "lines"}},
	{Name: "Badge", Kind: KindContent, Attrs: []string{"tone"}},
	{Name: "Avatar", Kind: KindContent, Attrs: []string{"name", "src", "size"}},
	{Name: "Icon", Kind: KindContent, Attrs: []string{"name", "tone", "size"}},
	{Name: "Image", Kind: KindContent, Attrs: []string{"src", "alt", "ratio", "width"}},
	{Name: "Link", Kind: KindContent, Attrs: []string{"href"}},
	{Name: "Code", Kind: KindContent, Attrs: []string{"block"}},

	{Name: "Button", Kind: KindControl, Attrs: []string{"variant", "size", "disabled", "icon", "onPress"}, Events: []string{"onPress"}},
	{Name: "Input", Kind: KindControl, Attrs: []string{"value", "placeholder", "label", "type", "onChange", "onSubmit"}, Events: []string{"onChange", "onSubmit"}},
	{Name: "TextArea", Kind: KindControl, Attrs: []string{"value", "placeholder", "label", "rows", "onChange"}, Events: []string{"onChange"}},
	{Name: "Select", Kind: KindControl, Attrs: []string{"value", "options", "label", "onChange"}, Events: []string{"onChange"}},
	{Name: "Option", Kind: KindInternal, Attrs: []string{"value"}},
	{Name: "Toggle", Kind: KindControl, Attrs: []string{"checked", "label", "onChange"}, Events: []string{"onChange"}},
	{Name: "Checkbox", Kind: KindControl, Attrs: []string{"checked", "label", "onChange"}, Events: []string{"onChange"}},
	{Name: "Slider", Kind: KindControl, Attrs: []string{"value", "min", "max", "step", "label", "unit", "onChange"}, Events: []string{"onChange"}},
	{Name: "Tabs", Kind: KindControl, Attrs: []string{"value", "onChange"}, Events: []string{"onChange"}},
	{Name: "Tab", Kind: KindInternal, Attrs: []string{"title"}},
	{Name: "Segmented", Kind: KindControl, Attrs: []string{"value", "options", "onChange"}, Events: []string{"onChange"}},

	{Name: "Metric", Kind: KindData, Attrs: []string{"label", "value", "delta", "tone"}},
	{Name: "Metrics", Kind: KindData, Attrs: []string{"items"}},
	{Name: "Chart", Kind: KindData, Attrs: []string{"kind", "title", "labels", "series", "unit", "stacked"}},
	{Name: "Table", Kind: KindData, Attrs: []string{"title", "columns", "rows", "sortable"}},
	{Name: "List", Kind: KindData, Attrs: []string{"variant", "title", "items"}},
	{Name: "ListItem", Kind: KindInternal, Attrs: []string{"title", "subtitle", "value", "badge", "status", "tone", "checked"}},
	{Name: "Comparison", Kind: KindData, Attrs: []string{"columns"}},
	{Name: "Callout", Kind: KindData, Attrs: []string{"tone", "title"}},
	{Name: "Actions", Kind: KindData, Attrs: []string{"items"}},

	{Name: "Card", Kind: KindFrame, Attrs: []string{"title", "subtitle"}},
}

var componentsByName = func() map[string]*Component {
	m := make(map[string]*Component, len(Components))
	for i := range Components {
		m[Components[i].Name] = &Components[i]
	}
	return m
}()

// Lookup returns the built-in component named name.
func Lookup(name string) (*Component, bool) {
	c, ok := componentsByName[name]
	return c, ok
}

// componentDecls declares every component name as a constant of the block's
// module, so a capitalized tag finds it in scope.
func componentDecls() string {
	names := make([]string, 0, len(Components))
	for _, c := range Components {
		names = append(names, c.Name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("const ")
	for i, n := range names {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(n)
		b.WriteString(" = ")
		b.WriteString(quoteJS(n))
	}
	b.WriteString(";")
	return b.String()
}
