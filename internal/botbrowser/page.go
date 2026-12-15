//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// A page as a bot reads it: its accessibility tree in lines, where everything
// one can use has a ref such as e12 that stays the same while it is there.

const (
	// maxPageRunes is how much of a page a bot gets at once.
	maxPageRunes = 16000
	// maxClickableRunes is how much text a plain box with a click handler may
	// hold and still count as one thing to click.
	maxClickableRunes = 200
	maxNameRunes      = 300
	// maxOptions is how many choices of a list are named.
	maxOptions = 40
)

// nodeRef is one element: the browser's ID of it, within a session. The
// browser counts anew after a navigation, so doc says of which page it is.
type nodeRef struct {
	session string
	id      int64
	frame   string
	doc     int
}

func (n nodeRef) key() nodeKey { return nodeKey{n.session, n.id} }

// nodeKey is an element of the page that is there now.
type nodeKey struct {
	session string
	id      int64
}

type axValue struct {
	Value any `json:"value"`
}

func (v axValue) text() string {
	switch x := v.Value.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strings.TrimSuffix(fmt.Sprintf("%g", x), ".0")
	}
	return fmt.Sprint(v.Value)
}

type axNode struct {
	ID         string   `json:"nodeId"`
	Ignored    bool     `json:"ignored"`
	Role       axValue  `json:"role"`
	Name       axValue  `json:"name"`
	Value      axValue  `json:"value"`
	Children   []string `json:"childIds"`
	ParentID   string   `json:"parentId"`
	Backend    int64    `json:"backendDOMNodeId"`
	Properties []struct {
		Name  string  `json:"name"`
		Value axValue `json:"value"`
	} `json:"properties"`
}

func (n *axNode) property(name string) string {
	for _, p := range n.Properties {
		if p.Name == name {
			return p.Value.text()
		}
	}
	return ""
}

// roles a bot can use.
var usable = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true, "combobox": true, "checkbox": true, "radio": true, "switch": true,
	"slider": true, "spinbutton": true, "menuitem": true, "menuitemcheckbox": true, "menuitemradio": true, "tab": true, "option": true,
	"treeitem": true, "listbox": true, "Date": true, "DateTime": true, "InputTime": true, "ColorWell": true, "DisclosureTriangle": true,
	"PopUpButton": true, "ToggleButton": true, "Video": true, "Audio": true, "Canvas": true,
}

// roles that group others and are worth a line of their own.
var groups = map[string]bool{
	"navigation": true, "main": true, "banner": true, "contentinfo": true, "complementary": true, "form": true, "search": true,
	"dialog": true, "alertdialog": true, "alert": true, "status": true, "list": true, "listitem": true, "table": true, "grid": true, "row": true,
	"cell": true, "gridcell": true, "columnheader": true, "rowheader": true, "heading": true, "tablist": true, "tabpanel": true, "menu": true,
	"menubar": true, "tree": true, "treegrid": true, "article": true, "toolbar": true, "radiogroup": true, "progressbar": true, "meter": true,
}

// roles that count only with a name.
var named = map[string]bool{"region": true, "group": true, "figure": true, "image": true, "Iframe": true, "math": true, "note": true, "tooltip": true}

// blocks end a run of text.
var blocks = map[string]bool{"paragraph": true, "LabelText": true, "blockquote": true, "Pre": true, "generic": false, "DescriptionListTerm": true, "DescriptionListDetail": true, "caption": true, "figcaption": true}

var roleNames = map[string]string{
	"Iframe": "frame", "Date": "date field", "DateTime": "date and time field", "InputTime": "time field", "ColorWell": "color field",
	"DisclosureTriangle": "expander", "PopUpButton": "combobox", "ToggleButton": "button", "Video": "video", "Audio": "audio", "Canvas": "canvas",
}

type line struct {
	depth int
	text  string
	plain bool // text alone
	end   bool // a run of text ends here
	ref   string
	href  string // where a link leads
}

// key is what of a line counts as a change of the page.
func (l line) key() string { return strings.Replace(l.text, " [focused]", "", 1) }

// reading collects one look at a page.
type reading struct {
	s      *Screen
	t      *tab
	ctx    context.Context
	click  map[nodeKey]bool
	hints  map[nodeKey]string // what an element without a name may be
	usable int                // refs given in the subtree being read
}

type framePart struct {
	session, frame string
	doc            int
	nodes          map[string]*axNode
	root           *axNode
}

// read returns the page's lines.
func (s *Screen) read(ctx context.Context, t *tab) ([]line, error) {
	t.mu.Lock()
	crashed, dialog := t.crashed, t.dialog
	t.mu.Unlock()
	switch {
	case crashed:
		return nil, errors.New("the page crashed. Open it again")
	case dialog != nil:
		return nil, dialogWaits(dialog)
	}
	r := &reading{s: s, t: t, ctx: ctx, click: map[nodeKey]bool{}, hints: map[nodeKey]string{}}
	r.clickables(t.session)
	part, err := r.part(t.session, "")
	if err != nil {
		return nil, err
	}
	return dropLabels(mergeText(r.children(part, part.root, 0, false))), nil
}

// dropLabels leaves out text that only names the field after it, as the field
// says its name itself.
func dropLabels(lines []line) []line {
	out := lines[:0:0]
	for i, l := range lines {
		if l.plain && i+1 < len(lines) && strings.Contains(lines[i+1].text, quote(strings.TrimSuffix(l.text, ":"))) {
			continue
		}
		out = append(out, l)
	}
	return out
}

func dialogWaits(d *Dialog) error {
	return fmt.Errorf("the page asks %s and waits for an answer. Use action dialog", quote(d.Text))
}

func (r *reading) part(session, frame string) (*framePart, error) {
	var got struct {
		Nodes []*axNode `json:"nodes"`
	}
	params := map[string]any{}
	if frame != "" {
		params["frameId"] = frame
	}
	doc := r.t.docOf(session)
	if err := r.t.p.call(r.ctx, session, "Accessibility.getFullAXTree", params, &got); err != nil {
		return nil, err
	}
	p := &framePart{session: session, frame: frame, doc: doc, nodes: make(map[string]*axNode, len(got.Nodes))}
	for _, n := range got.Nodes {
		p.nodes[n.ID] = n
		if n.ParentID == "" && p.root == nil {
			p.root = n
		}
	}
	if p.root == nil {
		return nil, errors.New("the page is empty")
	}
	return p, nil
}

// clickables finds elements that react to a click without saying so in their
// role: those with a handler, and those that show the hand.
func (r *reading) clickables(session string) {
	var got struct {
		Strings   []string `json:"strings"`
		Documents []struct {
			Nodes struct {
				Parent  []int   `json:"parentIndex"`
				Backend []int64 `json:"backendNodeId"`
				Attrs   [][]int `json:"attributes"`
				Click   struct {
					Index []int `json:"index"`
				} `json:"isClickable"`
			} `json:"nodes"`
			Layout struct {
				Node   []int   `json:"nodeIndex"`
				Styles [][]int `json:"styles"`
			} `json:"layout"`
		} `json:"documents"`
	}
	if r.t.p.call(r.ctx, session, "DOMSnapshot.captureSnapshot", map[string]any{"computedStyles": []string{"cursor"}}, &got) != nil {
		return
	}
	for _, d := range got.Documents {
		for i, attrs := range d.Nodes.Attrs {
			if hint := hintOf(got.Strings, attrs); hint != "" && i < len(d.Nodes.Backend) && i < len(d.Nodes.Parent) {
				r.hints[nodeKey{session, d.Nodes.Backend[i]}] = hint
				// An icon often says what its button is.
				if up := d.Nodes.Parent[i]; up >= 0 && up < len(d.Nodes.Backend) {
					if k := (nodeKey{session, d.Nodes.Backend[up]}); r.hints[k] == "" {
						r.hints[k] = hint
					}
				}
			}
		}
		hand := map[int]bool{}
		for i, n := range d.Layout.Node {
			if i < len(d.Layout.Styles) && len(d.Layout.Styles[i]) == 1 {
				if c := d.Layout.Styles[i][0]; c >= 0 && c < len(got.Strings) && got.Strings[c] == "pointer" {
					hand[n] = true
				}
			}
		}
		mark := func(i int) {
			if i < len(d.Nodes.Backend) {
				r.click[nodeKey{session, d.Nodes.Backend[i]}] = true
			}
		}
		for n := range hand {
			// The cursor is inherited, so only the outermost element counts.
			if n < len(d.Nodes.Parent) && !hand[d.Nodes.Parent[n]] {
				mark(n)
			}
		}
		for _, n := range d.Nodes.Click.Index {
			mark(n)
		}
	}
}

// hintOf reads what an element is from its attributes, best first.
func hintOf(strs []string, attrs []int) string {
	found := map[string]string{}
	for i := 0; i+1 < len(attrs); i += 2 {
		if n, v := attrs[i], attrs[i+1]; n >= 0 && v >= 0 && n < len(strs) && v < len(strs) {
			found[strs[n]] = strs[v]
		}
	}
	for _, name := range []string{"title", "alt", "data-testid", "id", "class"} {
		if v := strings.Join(strings.Fields(found[name]), " "); v != "" {
			return short(v, 60)
		}
	}
	return ""
}

func (r *reading) children(p *framePart, n *axNode, depth int, quiet bool) []line {
	var out []line
	for _, id := range n.Children {
		if c := p.nodes[id]; c != nil {
			out = append(out, r.node(p, c, depth, quiet)...)
		}
	}
	return out
}

func (r *reading) node(p *framePart, n *axNode, depth int, quiet bool) []line {
	role, name := n.Role.text(), short(strings.Join(strings.Fields(n.Name.text()), " "), maxNameRunes)
	if n.Ignored {
		return r.clickable(p, n, depth, quiet)
	}
	switch role {
	case "InlineTextBox", "LineBreak", "ListMarker":
		return nil
	case "StaticText":
		if quiet || name == "" {
			return nil
		}
		return []line{{depth: depth, text: name, plain: true}}
	case "Iframe", "IframePresentational":
		return r.frame(p, n, name, depth)
	case "MenuListPopup":
		return options(p, n, depth)
	}
	use := usable[role] || n.property("focusable") == "true" && !groups[role] && role != "RootWebArea"
	if !use && !groups[role] && !(named[role] && name != "") {
		lines := r.clickable(p, n, depth, quiet)
		if blocks[role] && len(lines) > 0 {
			lines[len(lines)-1].end = true
		}
		return lines
	}
	ref := ""
	if use {
		ref = r.ref(p, n)
	}
	kids := r.children(p, n, depth+1, quiet || name != "" && !groupWithText(role))
	switch role {
	case "textbox", "searchbox", "Date", "DateTime", "InputTime", "ColorWell":
		kids = nil // what is in it is its value
	}
	if role == "combobox" || role == "PopUpButton" {
		kids = slices.DeleteFunc(kids, func(l line) bool { return l.plain })
	}
	kids = mergeText(kids)
	if !use && name == "" && len(kids) == 0 {
		return nil
	}
	text := role
	if better := roleNames[role]; better != "" {
		text = better
	}
	if text == "generic" || text == "Section" {
		text = "item"
	}
	switch {
	case name != "" && !(groupWithText(role) && len(kids) > 0):
		text += " " + quote(name)
	case use && name == "" && len(kids) == 0:
		if hint := r.hints[nodeKey{p.session, n.Backend}]; hint != "" {
			text += " (" + hint + ")"
		}
	}
	if ref != "" {
		text += " [ref=" + ref + "]"
	}
	text += r.state(p, n, role)
	href := ""
	if role == "link" {
		href = n.property("url")
	}
	if len(kids) == 1 && kids[0].plain {
		return []line{{depth: depth, text: text + ": " + kids[0].text, ref: ref, href: href}}
	}
	if !use {
		if lines := simpler(role, depth, kids); lines != nil {
			return lines
		}
	}
	return append([]line{{depth: depth, text: text, ref: ref, href: href}}, kids...)
}

// options lists the choices of a list of the page's own, which are selected by
// name rather than clicked.
func options(p *framePart, n *axNode, depth int) []line {
	var out []line
	total := 0
	var walk func(n *axNode)
	walk = func(n *axNode) {
		for _, id := range n.Children {
			c := p.nodes[id]
			if c == nil {
				continue
			}
			if c.Role.text() != "option" {
				walk(c)
				continue
			}
			if total++; total > maxOptions {
				continue
			}
			text := "option " + quote(short(c.Name.text(), maxNameRunes))
			if c.property("selected") == "true" {
				text += " [selected]"
			}
			if c.property("disabled") == "true" {
				text += " [disabled]"
			}
			out = append(out, line{depth: depth, text: text})
		}
	}
	walk(n)
	if total > maxOptions {
		out = append(out, line{depth: depth, text: fmt.Sprintf("(%d more options, which can be selected by name too)", total-maxOptions)})
	}
	return out
}

// simpler leaves out what a part of a list or table adds around a single
// thing, and writes a row of plain cells in one line.
func simpler(role string, depth int, kids []line) []line {
	direct, cells := 0, []string{}
	for _, k := range kids {
		if k.depth == depth+1 {
			direct++
		}
		kind, text, ok := strings.Cut(k.text, ": ")
		if ok && k.ref == "" && k.depth == depth+1 && (kind == "cell" || kind == "gridcell" || kind == "columnheader" || kind == "rowheader") {
			cells = append(cells, text)
		}
	}
	switch {
	case role == "row" && len(cells) == len(kids) && len(kids) > 0:
		return []line{{depth: depth, text: "row: " + strings.Join(cells, " | ")}}
	case direct == 1 && (role == "listitem" || role == "cell" || role == "gridcell"):
		out := slices.Clone(kids)
		for i := range out {
			out[i].depth--
		}
		return out
	}
	return nil
}

// groupWithText reports roles whose name is only their content again.
func groupWithText(role string) bool {
	switch role {
	case "row", "cell", "gridcell", "listitem", "article", "alert", "status":
		return true
	}
	return false
}

// clickable shows an element without a role of its own: its content, and as
// one thing to click when it reacts to clicks and nothing inside does.
func (r *reading) clickable(p *framePart, n *axNode, depth int, quiet bool) []line {
	before := r.usable
	lines := r.children(p, n, depth, quiet)
	if !r.click[nodeKey{p.session, n.Backend}] || r.usable != before || quiet {
		return lines
	}
	lines = mergeText(lines)
	var words []string
	size := 0
	for _, l := range lines {
		words = append(words, l.text)
		size += len([]rune(l.text))
	}
	if size > maxClickableRunes || len(lines) == 0 && n.Ignored {
		return lines
	}
	text := "clickable"
	if len(words) > 0 {
		text += " " + quote(strings.Join(words, " "))
	} else if hint := r.hints[nodeKey{p.session, n.Backend}]; hint != "" {
		text += " (" + hint + ")"
	}
	ref := r.ref(p, n)
	return []line{{depth: depth, text: text + " [ref=" + ref + "]", ref: ref}}
}

func (r *reading) frame(p *framePart, n *axNode, name string, depth int) []line {
	var got struct {
		Node struct {
			FrameID string `json:"frameId"`
		} `json:"node"`
	}
	if r.t.p.call(r.ctx, p.session, "DOM.describeNode", map[string]any{"backendNodeId": n.Backend}, &got) != nil || got.Node.FrameID == "" {
		return nil
	}
	session, frame := p.session, got.Node.FrameID
	r.t.mu.Lock()
	own, apart := r.t.frames[frame]
	r.t.mu.Unlock()
	if apart {
		session, frame = own.session, ""
		r.clickables(session)
	}
	part, err := r.part(session, frame)
	if err != nil {
		return nil
	}
	kids := mergeText(r.children(part, part.root, depth+1, false))
	if len(kids) == 0 {
		return nil
	}
	text := "frame"
	if name != "" {
		text += " " + quote(name)
	}
	return append([]line{{depth: depth, text: text}}, kids...)
}

// ref names an element, with the same name as the last time.
func (r *reading) ref(p *framePart, n *axNode) string {
	r.usable++
	node := nodeRef{session: p.session, id: n.Backend, frame: p.frame, doc: p.doc}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if name := r.s.names[node]; name != "" {
		return name
	}
	r.s.count++
	name := fmt.Sprintf("e%d", r.s.count)
	r.s.names[node], r.s.refs[name] = name, node
	return name
}

func (r *reading) state(p *framePart, n *axNode, role string) string {
	var out strings.Builder
	if level := n.property("level"); role == "heading" && level != "" {
		out.WriteString(" [level=" + level + "]")
	}
	for _, flag := range []string{"checked", "pressed", "selected", "expanded", "disabled", "required", "invalid", "readonly", "focused"} {
		switch v := n.property(flag); {
		case v == "" || v == "false":
			if flag == "expanded" && v == "false" {
				out.WriteString(" [collapsed]")
			}
			if (flag == "checked" || flag == "pressed") && v == "false" {
				out.WriteString(" [not " + flag + "]")
			}
		case v == "true":
			out.WriteString(" [" + flag + "]")
		default:
			out.WriteString(" [" + flag + "=" + v + "]")
		}
	}
	value := strings.TrimSpace(n.Value.text())
	switch {
	case value == "":
	case strings.Trim(value, "•") == "":
		out.WriteString(": (filled in, hidden)")
	case value != n.Name.text():
		out.WriteString(": " + quote(short(value, 1000)))
	}
	return out.String()
}

// mergeText joins runs of text into one line each.
func mergeText(lines []line) []line {
	out := lines[:0:0]
	for _, l := range lines {
		if n := len(out) - 1; l.plain && n >= 0 && out[n].plain && !out[n].end && out[n].depth == l.depth {
			out[n].text += " " + l.text
			out[n].end = l.end
			continue
		}
		out = append(out, l)
	}
	return out
}

func (l line) String() string { return strings.Repeat("  ", l.depth) + "- " + l.text }

// limited writes lines until max is reached, and says what is left out.
func limited(lines []line, max int) string {
	var sb strings.Builder
	for i, l := range lines {
		s := l.String()
		if sb.Len()+len(s) > max {
			fmt.Fprintf(&sb, "(%d more lines. Look at a part by its ref, or search the page with find.)\n", len(lines)-i)
			break
		}
		sb.WriteString(s)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// within returns the part of the page under ref.
func within(lines []line, ref string) []line {
	for i, l := range lines {
		if l.ref != ref {
			continue
		}
		end := i + 1
		for end < len(lines) && lines[end].depth > l.depth {
			end++
		}
		out := slices.Clone(lines[i:end])
		for j := range out {
			out[j].depth -= l.depth
		}
		return out
	}
	return nil
}

// matching returns the lines that hold text, each with the line around it.
func matching(lines []line, text string) []line {
	text = strings.ToLower(strings.TrimSpace(text))
	keep := map[int]bool{}
	for i, l := range lines {
		if !strings.Contains(strings.ToLower(l.text), text) {
			continue
		}
		keep[i] = true
		for j, depth := i-1, l.depth; j >= 0 && depth > 0; j-- {
			if lines[j].depth < depth {
				keep[j], depth = true, lines[j].depth
			}
		}
		for j := i + 1; j < len(lines) && j <= i+3 && lines[j].depth > l.depth; j++ {
			keep[j] = true
		}
	}
	var out []line
	for i, l := range lines {
		if keep[i] {
			out = append(out, l)
		}
	}
	return out
}

// withLinks writes the addresses of links next to them.
func withLinks(lines []line) []line {
	out := slices.Clone(lines)
	for i, l := range out {
		if l.href != "" {
			out[i].text += " -> " + short(l.href, 500)
		}
	}
	return out
}

// news returns the lines that were not there before. all is true when so much
// changed that the whole page says it better.
func news(before []string, now []line) (changed []line, all bool) {
	had := map[string]int{}
	for _, s := range before {
		had[s]++
	}
	for _, l := range now {
		if key := l.key(); had[key] > 0 {
			had[key]--
			continue
		}
		changed = append(changed, l)
	}
	return changed, len(changed)*2 > len(now)
}

// isolated returns an execution context of Kong's own in a frame, so a page
// that changed its built-in functions cannot mislead Kong.
func (t *tab) isolated(ctx context.Context, node nodeRef) (int64, error) {
	frame := node.frame
	if frame == "" {
		frame = t.target
		t.mu.Lock()
		for id, f := range t.frames {
			if f.session == node.session {
				frame = id
			}
		}
		t.mu.Unlock()
	}
	var got struct {
		ID int64 `json:"executionContextId"`
	}
	err := t.p.call(ctx, node.session, "Page.createIsolatedWorld", map[string]any{"frameId": frame, "worldName": "kong"}, &got)
	return got.ID, err
}

// docOf counts the pages a session has shown.
func (t *tab) docOf(session string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.docs[session]
}

// on calls a method of the browser on an element that is still there.
func (t *tab) on(ctx context.Context, node nodeRef, method string, params map[string]any, out any) error {
	if t.docOf(node.session) != node.doc {
		return errStale
	}
	if params == nil {
		params = map[string]any{}
	}
	params["backendNodeId"] = node.id
	return t.p.call(ctx, node.session, method, params, out)
}

// run calls a function with the element as this.
func (t *tab) run(ctx context.Context, node nodeRef, function string, out any, args ...any) error {
	if t.docOf(node.session) != node.doc {
		return errStale
	}
	world, err := t.isolated(ctx, node)
	if err != nil {
		return err
	}
	var obj struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := t.p.call(ctx, node.session, "DOM.resolveNode", map[string]any{"backendNodeId": node.id, "executionContextId": world}, &obj); err != nil {
		return errStale
	}
	list := make([]map[string]any, 0, len(args))
	for _, a := range args {
		list = append(list, map[string]any{"value": a})
	}
	var got struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := t.p.call(ctx, node.session, "Runtime.callFunctionOn", map[string]any{
		"functionDeclaration": function, "objectId": obj.Object.ObjectID, "arguments": list, "returnByValue": true, "awaitPromise": true, "userGesture": true,
	}, &got); err != nil {
		return err
	}
	if got.Exception != nil {
		msg, _, _ := strings.Cut(got.Exception.Exception.Description, "\n")
		return errors.New("the page could not do it: " + msg)
	}
	if out == nil || len(got.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(got.Result.Value, out)
}

var errStale = errors.New("this is not on the page any more. Look at the page again")
