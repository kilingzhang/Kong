package answerui

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MoeForge/moejs"

	"kong/internal/genui"
)

const bakeSale = `<script>
const [sold, setSold] = useState(10)
const price = 2
</script>
<Card title="Bake sale" subtitle='Saturday &middot; hall'>
  <Row>
    <Metric label="Cookies sold" value={sold} />
    <Metric label="Raised" value={` + "`$${sold * price}`" + `} tone="positive" />
  </Row>
  <Text muted>
    Every cookie is
    two dollars.
  </Text>
  {sold > 12 && <Badge tone="accent">Busy</Badge>}
  {["Oat", "Choc", "Lemon"].filter(n => n.length < 5).map(n => <ListItem key={n}>{n}</ListItem>)}
  <Button variant="primary" onPress={() => setSold(sold + 1)}>Sell a cookie</Button>
</Card>
<script>
function Footer({ children }) { return <Text variant="caption">{children}</Text> }
</script>
<Footer>Thanks for helping</Footer>
`

// evalProgram runs a compiled program's first render with no-op host
// functions, as a session would, and returns its tree.
func evalProgram(t *testing.T, prog *Program) *Render {
	t.Helper()
	mod, err := moejs.Compile("block.js", prog.Source)
	if err != nil {
		t.Fatalf("compiled program is not valid JavaScript: %v\n%s", err, prog.Source[len(prelude):])
	}
	rt := moejs.NewRuntime(moejs.Options{DisableDynamicCode: true})
	noop := func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) { return moejs.Undefined(), nil }
	for _, name := range []string{"__schedule", "__cancel", "__act", "__log"} {
		_ = rt.SetGlobal(name, rt.Function(name, 0, noop))
	}
	if err := rt.Load(mod); err != nil {
		t.Fatalf("load: %v", err)
	}
	hook, err := mod.Hook("__render")
	if err != nil {
		t.Fatal(err)
	}
	out, err := rt.Call(hook)
	if err != nil {
		t.Fatalf("render: %v\n%s", err, prog.Source[len(prelude):])
	}
	r, err := decodeRender(out.String())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCompileRendersTheBlock(t *testing.T) {
	prog, err := Compile(bakeSale, false)
	if err != nil {
		t.Fatal(err)
	}
	r := evalProgram(t, prog)
	if len(r.Nodes) != 2 {
		t.Fatalf("top-level nodes = %d, want Card and the footer's Text: %+v", len(r.Nodes), r.Nodes)
	}
	card := r.Nodes[0]
	if card.Type != "Card" || card.String("title") != "Bake sale" || card.String("subtitle") != "Saturday · hall" {
		t.Fatalf("card = %+v", card)
	}
	var types []string
	for _, ch := range card.Children {
		types = append(types, ch.Type)
	}
	if got := strings.Join(types, ","); got != "Row,Text,ListItem,ListItem,Button" {
		t.Fatalf("card children = %s", got)
	}
	raised := card.Children[0].Children[1]
	if raised.String("value") != "$20" || raised.String("tone") != "positive" {
		t.Fatalf("raised metric = %+v", raised.Props)
	}
	if got := card.Children[1].TextContent(); got != "Every cookie is two dollars." {
		t.Fatalf("JSX text = %q", got)
	}
	if !card.Children[1].Bool("muted") {
		t.Fatal("a bare attribute is true")
	}
	if card.Children[2].Key() != "Oat" || card.Children[3].TextContent() != "Choc" {
		t.Fatalf("mapped items = %+v", card.Children[2:4])
	}
	if _, ok := card.Children[4].Handler("onPress"); !ok {
		t.Fatalf("button has no handler: %+v", card.Children[4].Props)
	}
	footer := r.Nodes[1]
	if footer.Type != "Text" || footer.String("variant") != "caption" || footer.TextContent() != "Thanks for helping" {
		t.Fatalf("a component the block defines renders through it: %+v", footer)
	}
}

// Every prefix of a block, as it streams in, compiles to a program that
// runs, and its tree is the start of the finished block's tree.
func TestCompileEveryPrefixIsAPrefixOfTheTree(t *testing.T) {
	full, err := Compile(bakeSale, false)
	if err != nil {
		t.Fatal(err)
	}
	want := evalProgram(t, full).Nodes
	for i := 0; i <= len(bakeSale); i++ {
		if !utf8.ValidString(bakeSale[:i]) {
			continue
		}
		prefix := bakeSale[:i]
		prog, err := Compile(prefix, true)
		if err != nil {
			t.Fatalf("prefix %d (%q) failed: %v", i, tail(prefix), err)
		}
		got := evalProgram(t, prog).Nodes
		if !nodesPrefix(got, want) {
			t.Fatalf("prefix %d (%q) rendered %+v, not a prefix of %+v", i, tail(prefix), got, want)
		}
	}
}

func tail(s string) string {
	if len(s) > 40 {
		return "…" + s[len(s)-40:]
	}
	return s
}

// nodesPrefix reports whether got is the start of want: every node but the
// last equal, the last a prefix of its counterpart.
func nodesPrefix(got, want []Node) bool {
	if len(got) > len(want) {
		return false
	}
	for i := range got {
		if i < len(got)-1 {
			if !reflect.DeepEqual(got[i], want[i]) {
				return false
			}
			continue
		}
		if !nodePrefix(got[i], want[i]) {
			return false
		}
	}
	return true
}

func nodePrefix(got, want Node) bool {
	if got.Type != want.Type {
		return false
	}
	if got.IsText() {
		return strings.HasPrefix(want.Text, got.Text)
	}
	// Handlers are numbered in render order, so a prefix numbers the same.
	if !reflect.DeepEqual(got.Props, want.Props) {
		return false
	}
	return nodesPrefix(got.Children, want.Children)
}

func TestCompileTellsComparisonsFromElements(t *testing.T) {
	src := `<script>
const a = 1, b = 2
const less = a < b
const re = /<b>/g
const n = [3, 1, 2].sort((x, y) => x < y ? -1 : 1)
let i = 0; i++ < 2
const label = less ? "yes" : "no"
</script>
<Text>{label} {n.join(",")} {"<b>".replace(re, "")} {a<b?"lt":"ge"}</Text>`
	prog, err := Compile(src, false)
	if err != nil {
		t.Fatal(err)
	}
	r := evalProgram(t, prog)
	if got := r.Nodes[0].TextContent(); got != "yes 1,2,3  lt" {
		t.Fatalf("text = %q", got)
	}
}

func TestCompileTopLevelTextAndExpressions(t *testing.T) {
	prog, err := Compile("Hello **there**\n{1 + 1}\n<Divider />", false)
	if err != nil {
		t.Fatal(err)
	}
	r := evalProgram(t, prog)
	if len(r.Nodes) != 3 || r.Nodes[0].Type != "Text" || r.Nodes[0].TextContent() != "Hello **there**" ||
		!r.Nodes[1].IsText() || r.Nodes[1].Text != "2" || r.Nodes[2].Type != "Divider" {
		t.Fatalf("nodes = %+v", r.Nodes)
	}
}

func TestCompileUnknownTagsStayStrings(t *testing.T) {
	prog, err := Compile(`<div class="x">hi</div>`, false)
	if err != nil {
		t.Fatal(err)
	}
	r := evalProgram(t, prog)
	if r.Nodes[0].Type != "div" || r.Nodes[0].Known() {
		t.Fatalf("node = %+v", r.Nodes[0])
	}
}

func TestCompileReportsMistakesOfAFinishedBlock(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"<Card><Text>hi</Card>", "</Card> closes <Text>"},
		{"<Card>", "<Card> is never closed"},
		{"<script>const a = 1", "<script> is never closed"},
		{"<script>const s = 'oops</script>", "ends inside a string"},
		{"<Card title=", "never finished"},
		{"{1 + ", "never closed"},
	} {
		_, err := Compile(tc.src, false)
		var se *SyntaxError
		if !errors.As(err, &se) || !strings.Contains(se.Msg, tc.want) {
			t.Errorf("Compile(%q) = %v, want a syntax error with %q", tc.src, err, tc.want)
		}
		if _, err := Compile(tc.src, true); err != nil && !strings.Contains(tc.src, "</Card>") && !strings.Contains(tc.src, "'oops") {
			t.Errorf("Compile(%q, open) = %v: a streaming block leaves the unfinished part out", tc.src, err)
		}
	}
}

func TestCompileRefusesLargeBlocks(t *testing.T) {
	if _, err := Compile(strings.Repeat("a", MaxSourceBytes+1), false); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestDecodeRenderBoundsTheTree(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"nodes":[`)
	for i := 0; i < MaxNodes+10; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`"x"`)
	}
	b.WriteString(`]}`)
	r, err := decodeRender(b.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Nodes) != MaxNodes || !r.Truncated {
		t.Fatalf("nodes = %d truncated = %v", len(r.Nodes), r.Truncated)
	}
	deep := strings.Repeat(`{"t":"Box","c":[`, MaxDepth+2) + strings.Repeat(`]}`, MaxDepth+2)
	r, err = decodeRender(`{"nodes":[` + deep + `]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Truncated {
		t.Fatal("a tree deeper than MaxDepth must be cut")
	}
}

func FuzzCompile(f *testing.F) {
	f.Add(bakeSale, true)
	f.Add("<Card>{`a${<Text>x</Text>}`}</Card>", false)
	f.Add("<script>/[<]/.test('<')</script><Text>{a<b}</Text>", false)
	f.Add("<<<>>>{{}}</></script>", true)
	f.Fuzz(func(t *testing.T, src string, open bool) {
		prog, err := Compile(src, open)
		if err != nil {
			return
		}
		if !strings.HasPrefix(prog.Source, prelude) {
			t.Fatal("program lost its runtime")
		}
	})
}

func TestFromUISpecReadsOldCards(t *testing.T) {
	spec, err := genui.ValidateUISpec(`{"title":"Trip","subtitle":"Two cities","blocks":[
{"type":"metrics","items":[{"label":"Days","value":"5","tone":"positive"}]},
{"type":"tabs","tabs":[{"label":"Paris","blocks":[{"type":"text","text":"Museums","muted":true}]},{"label":"Rome","blocks":[{"type":"callout","tone":"warning","title":"Heat","body":"Bring **water**"}]}]},
{"type":"table","columns":[{"label":"Day"},{"label":"Cost","align":"right"}],"rows":[["Mon","$10"]]},
{"type":"chart","kind":"line","labels":["a","b"],"series":[{"name":"x","values":[1,2.5]}]},
{"type":"comparison","compare":[{"title":"A","recommended":true,"rows":[{"label":"Price","value":"1"}]}]},
{"type":"actions","items":[{"label":"Plan","prompt":"Plan it"},{"label":"Copy","copy_text":"hi"}]},
{"type":"divider"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := FromUISpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	card := r.Nodes[0]
	if card.Type != "Card" || card.String("title") != "Trip" || card.String("subtitle") != "Two cities" {
		t.Fatalf("card = %+v", card)
	}
	var types []string
	for _, ch := range card.Children {
		types = append(types, ch.Type)
		if !ch.Known() {
			t.Fatalf("%s is not a component", ch.Type)
		}
	}
	if got := strings.Join(types, ","); got != "Metrics,Tabs,Table,Chart,Comparison,Actions,Divider" {
		t.Fatalf("children = %s", got)
	}
	tabs := card.Children[1]
	if len(tabs.Children) != 2 || tabs.Children[1].String("title") != "Rome" {
		t.Fatalf("tabs = %+v", tabs)
	}
	callout := tabs.Children[1].Children[0]
	if callout.Type != "Callout" || callout.String("tone") != "warn" || callout.TextContent() != "Bring **water**" {
		t.Fatalf("callout = %+v", callout)
	}
	if text := tabs.Children[0].Children[0]; !text.Bool("muted") || text.TextContent() != "Museums" {
		t.Fatalf("text = %+v", text)
	}
	chart := card.Children[3]
	series, _ := chart.Props["series"].([]any)
	if chart.String("kind") != "line" || len(series) != 1 {
		t.Fatalf("chart = %+v", chart.Props)
	}
	items, _ := card.Children[5].Props["items"].([]any)
	if len(items) != 2 || items[1].(map[string]any)["copy_text"] != "hi" {
		t.Fatalf("actions = %+v", card.Children[5].Props)
	}
}

func TestDataComponentsReadTheirAttributes(t *testing.T) {
	prog, err := Compile(`<Metric label="Users" value={1200} delta="+4%" tone="good" />
<Table columns={["City", {label: "Temp", align: "end"}]} rows={[["Paris", 21.5], ["Rome", 27]]} />
<List variant="checklist"><ListItem checked>Flour</ListItem><ListItem title="Eggs" value={6} /></List>
<Chart values={[1, 2, 3]} labels={[2024, 2025, 2026]} title="Growth" />
<Callout tone="danger" title="Careful">Hot **pan**</Callout>
<Actions items={[{label: "Copy", copy: "x"}, {label: "Ask", prompt: "Why?", variant: "primary"}]} />
<List variant="checklist" />
<Text>not data</Text>`, false)
	if err != nil {
		t.Fatal(err)
	}
	nodes := evalProgram(t, prog).Nodes
	m := nodes[0].Block()
	if m == nil || m.Items[0].Value != "1200" || m.Items[0].Tone != "positive" {
		t.Fatalf("metric = %+v", m)
	}
	tb := nodes[1].Block()
	if tb == nil || tb.Columns[1].Align != "end" || tb.Rows[0][1] != "21.5" || tb.Rows[1][1] != "27" {
		t.Fatalf("table = %+v", tb)
	}
	l := nodes[2].Block()
	if l == nil || len(l.Items) != 2 || l.Items[0].Title != "Flour" || !l.Items[0].Checked || l.Items[1].Value != "6" {
		t.Fatalf("list = %+v", l)
	}
	ch := nodes[3].Block()
	if ch == nil || ch.Kind != "bar" || len(ch.Series) != 1 || ch.Series[0].Values[2] != 3 || ch.Labels[0] != "2024" {
		t.Fatalf("chart = %+v", ch)
	}
	co := nodes[4].Block()
	if co == nil || co.Tone != "negative" || co.Body != "Hot **pan**" {
		t.Fatalf("callout = %+v", co)
	}
	ac := nodes[5].Block()
	if ac == nil || ac.Items[0].CopyText != "x" || ac.Items[1].Style != "primary" {
		t.Fatalf("actions = %+v", ac)
	}
	if nodes[6].Block() != nil || nodes[7].Block() != nil {
		t.Fatal("an empty list or a non-data component has no block")
	}
}
