package answerview

import (
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui/answerui"
	"kong/internal/ui/live"
)

func press(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(name); err != nil {
		t.Fatalf("%v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
}

func wantText(t *testing.T, tt *ui.Tester, want ...string) {
	t.Helper()
	for _, w := range want {
		if !tt.HasText(w) {
			t.Errorf("no %q: %v", w, tt.Texts())
		}
	}
}

// The program hears of every change a person makes, and draws again with it;
// the control goes on under their hands.
func TestControlsTellTheProgram(t *testing.T) {
	tt := blockTester(t, `<script>
const [name, setName] = useState("")
const [on, setOn] = useState(false)
const [kind, setKind] = useState("tea")
const [tab, setTab] = useState(0)
const [size, setSize] = useState(2)
const [sent, setSent] = useState("")
</script>
<Input label="Name" value={name} onChange={setName} onSubmit={setSent} />
<Text>Hello {name}, sent {sent}</Text>
<Toggle label="Milk" checked={on} onChange={setOn} />
<Text>Milk is {on ? "in" : "out"}</Text>
<Segmented value={kind} onChange={setKind} options={[{value: "tea", label: "Tea"}, {value: "mate", label: "Mate"}]} />
<Text>Pours {kind}</Text>
<Slider label="Size" min={1} max={5} value={size} onChange={setSize} />
<Text>Size {size}</Text>
<Tabs value={tab} onChange={setTab}><Tab title="Hot"><Text>Body one</Text></Tab><Tab title="Cold"><Text>Body two</Text></Tab></Tabs>
<Text>Tab {tab}</Text>`)
	at := func(role ui.AccessRole, name string) ui.Rect {
		found, ok := tt.AccessByRole(role, name)
		if !ok {
			t.Fatalf("no %s", name)
		}
		return found.Bounds
	}
	field := at(ui.RoleTextField, "Name")
	tt.ClickAt(ui.Point{X: field.X + 30, Y: field.Y + field.H/2})
	for _, letter := range "Ada" {
		tt.Type(string(letter))
	}
	wantText(t, tt, "Hello Ada, sent")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	wantText(t, tt, "Hello Ada, sent Ada")

	press(t, tt, "Milk")
	wantText(t, tt, "Milk is in")
	press(t, tt, "Mate")
	wantText(t, tt, "Pours mate")
	press(t, tt, "Cold")
	wantText(t, tt, "Tab 1", "Body two")
	if tt.HasText("Body one") {
		t.Error("the first tab still shows")
	}
	slider := at(ui.RoleSlider, "Size")
	tt.ClickAt(ui.Point{X: slider.X + slider.W - 2, Y: slider.Y + 10})
	tt.Frame()
	wantText(t, tt, "Size 5")
}

// Without a program, as in an old saved card, the controls keep their own
// state, and what the program sets later wins.
func TestControlsKeepWhatThePersonSet(t *testing.T) {
	tt := blockTester(t, `<script>
const [n, setN] = useState(0)
</script>
<Checkbox label="Mine" />
<Checkbox label="Both" checked={n > 1} />
<Button onPress={() => setN(n + 1)}>Again</Button>
<Text>Drawn {n}</Text>`)
	checked := func(name string) bool {
		a, ok := tt.AccessNamed(name)
		if !ok {
			t.Fatalf("no %s", name)
		}
		return a.Checked
	}
	press(t, tt, "Mine")
	press(t, tt, "Again")
	wantText(t, tt, "Drawn 1")
	if !checked("Mine") || checked("Both") {
		t.Errorf("after one press: Mine %v, Both %v", checked("Mine"), checked("Both"))
	}
	press(t, tt, "Again")
	if !checked("Mine") || !checked("Both") {
		t.Errorf("after two: Mine %v, Both %v", checked("Mine"), checked("Both"))
	}
}

func TestTableSortsByItsHeaders(t *testing.T) {
	tt := blockTester(t, `<Table sortable columns={["Item", "Left"]} rows={[["Cakes", 12], ["Bread", 7], ["Cookies", 40]]} />`)
	order := func() string {
		var got []string
		for _, text := range tt.Texts() {
			if slices.Contains([]string{"Cakes", "Bread", "Cookies"}, text) {
				got = append(got, text)
			}
		}
		return strings.Join(got, " ")
	}
	for _, step := range []struct{ head, want string }{
		{"Item", "Bread Cakes Cookies"}, {"Item ↑", "Cookies Cakes Bread"}, {"Item ↓", "Cakes Bread Cookies"},
		{"Left", "Bread Cakes Cookies"},
	} {
		press(t, tt, step.head)
		if got := order(); got != step.want {
			t.Errorf("after %q: %s, want %s", step.head, got, step.want)
		}
	}
}

// A mouse reads a chart's values by pointing; a press keeps the point, and
// another on it lets it go.
func TestChartTellsThePointInspected(t *testing.T) {
	tt := blockTester(t, `<Chart kind="bar" title="Sales" labels={["Mon", "Tue"]} series={[{name: "Cookies", values: [12, 18]}]} />`)
	plot := func() ui.Rect {
		a, ok := tt.AccessNamed("Sales")
		if !ok {
			t.Fatal("no plot")
		}
		return a.Bounds
	}
	right, away := ui.Point{X: plot().X + plot().W*.75, Y: plot().Y + 60}, ui.Point{X: 2, Y: 1000}
	tt.MoveTo(right)
	tt.Frame()
	wantText(t, tt, "Cookies 18")
	tt.MoveTo(away)
	tt.Frame()
	if tt.HasText("Cookies 18") {
		t.Error("the point stays when the mouse leaves")
	}
	tt.ClickAt(right)
	tt.MoveTo(away)
	tt.Frame()
	wantText(t, tt, "Cookies 18")
	tt.ClickAt(right)
	tt.MoveTo(away)
	tt.Frame()
	if tt.HasText("Cookies 18") {
		t.Error("a second press does not let the point go")
	}
}

// The card in the conversation shows the start of a long list and a button for
// the rest; full screen shows it whole, with what was checked in the card.
func TestLongListShowsWholeFullScreen(t *testing.T) {
	var items strings.Builder
	for i := range 14 {
		items.WriteString(`<ListItem title="Step ` + string(rune('A'+i)) + `" />`)
	}
	sess := answerui.NewSession(nopHost{}, answerui.DefaultBudgets)
	t.Cleanup(sess.Close)
	sess.Update(`<Card title="Steps"><List variant="checklist">`+items.String()+`</List></Card>`, false)
	full, st := ui.NewSignal(""), &State{}
	tt := galleryWindow(t, func() {
		ui.DynamicOn(full.Get, func(path string) {
			ui.Column().Style(s.Padding(16)).Children(func() {
				v := galleryView(st, sess, 14)
				v.Width = live.Just(float32(500))
				if path != "" {
					v.Fullscreen = true
					DrawCardBody(v, nodesOf(sess), path)
					return
				}
				v.OnFullscreen = full.Set
				Draw(v, nodesOf(sess))
			})
		})
	}, 532, 900, false)
	wantText(t, tt, "Step A", "Step H")
	if tt.HasText("Step I") {
		t.Error("the card shows more than the first rows")
	}
	press(t, tt, "Step A")
	press(t, tt, "Show all 14 items")
	wantText(t, tt, "Step A", "Step N")
	if a, _ := tt.AccessNamed("Step A"); !a.Checked {
		t.Error("full screen forgets what was checked in the card")
	}
}

// An answer streams in: text holds back emphasis whose closing marker has not
// come, and what was there stays as more comes after it.
func TestTextStreamsIn(t *testing.T) {
	streaming := ui.NewSignal(true)
	sess := answerui.NewSession(nopHost{}, answerui.DefaultBudgets)
	t.Cleanup(sess.Close)
	sess.Update(`<Text>Light **wind`, true)
	tt := galleryWindow(t, func() {
		v := galleryView(&State{}, sess, 14)
		v.Width, v.Streaming = live.Just(float32(400)), streaming.Get
		Draw(v, nodesOf(sess))
	}, 420, 300, false)
	wantText(t, tt, "Light wind")
	sess.Update(`<Text>Light **wind** and sun</Text><Text>More</Text>`, false)
	streaming.Set(false)
	tt.Frame()
	wantText(t, tt, "Light wind and sun", "More")
}
