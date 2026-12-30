package answerview

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// galleryBlock uses every component, as an answer would: a comparison of
// two cities, a form, a group chat, data and the rest.
const galleryBlock = `<script>
const [sold, setSold] = useState(12)
const [stall, setStall] = useState("Hall")
const [price, setPrice] = useState(2)
</script>
<Card title="Weekend in two cities" subtitle="Forecast for Saturday and Sunday">
  <Row>
    <Box>
      <Row><Text variant="heading">Paris</Text><Spacer /><Badge tone="positive">Sunny</Badge></Row>
      <Text variant="title">21°</Text>
      <Text muted>Light wind, **dry** all day</Text>
    </Box>
    <Box>
      <Row><Text variant="heading">Rome</Text><Spacer /><Badge tone="warn">Hot</Badge></Row>
      <Text variant="title">29°</Text>
      <Text muted>Clear skies, *very* warm afternoon</Text>
    </Box>
  </Row>
  <Metric label="Flights" value="$184" delta="-12%" tone="positive" />
  <Metric label="Hotels" value="$96/night" />
  <Metric label="Rain" value="10%" delta="+5%" tone="negative" />
</Card>
<Card title="Bake sale stall">
  <Stack>
    <Input label="Your name" placeholder="Ada" />
    <Select label="Stall" value={stall} onChange={setStall} options={["Front", "Hall", "Garden"]} />
    <Toggle label="Bring a cash float" checked />
    <Checkbox label="Gluten free options" />
    <Slider label="Price per cookie" min={1} max={5} step={0.5} value={price} onChange={setPrice} unit=" $" />
    <Segmented options={["Cookies", "Cakes", "Bread"]} />
    <Text>Sold so far: **{sold}**, raised ${sold * price}</Text>
    <Row>
      <Button variant="primary" onPress={() => setSold(sold + 1)}>Sell a cookie</Button>
      <Button onPress={() => setSold(0)}>Reset</Button>
      <Button variant="ghost">Details</Button>
      <Button variant="danger" size="sm">Delete</Button>
    </Row>
  </Stack>
</Card>
<Card title="Group chat">
  <Stack gap="sm">
    <Row align="start">
      <Avatar name="Ada Lovelace" />
      <Stack gap="xs">
        <Text variant="label">Ada</Text>
        <Box padding="sm">Who brings the trays on Saturday?</Box>
      </Stack>
    </Row>
    <Row align="start">
      <Avatar name="Grace Hopper" />
      <Stack gap="xs">
        <Text variant="label">Grace</Text>
        <Box padding="sm" tone="accent">I can, and two folding tables.</Box>
      </Stack>
    </Row>
  </Stack>
</Card>
<Tabs>
  <Tab title="Sales">
    <Chart kind="bar" labels={["Mon", "Tue", "Wed", "Thu", "Fri"]} series={[{name: "Cookies", values: [12, 18, 9, 22, 30]}, {name: "Cakes", values: [4, 6, 3, 8, 11]}]} />
  </Tab>
  <Tab title="Stock">
    <Table sortable columns={["Item", {label: "Left", align: "end"}]} rows={[["Cookies", 40], ["Cakes", 12]]} />
  </Tab>
</Tabs>
<List variant="timeline">
  <ListItem title="Bake" subtitle="Friday evening" status="Done" tone="positive" />
  <ListItem title="Set up" subtitle="Saturday 8am" />
  <ListItem title="Sell" subtitle="Saturday 9am to 1pm" />
</List>
<Comparison columns={[{title: "Hall", recommended: true, badge: "Best", rows: [{label: "Foot traffic", value: "High"}, {label: "Cost", value: "$20"}]}, {title: "Garden", rows: [{label: "Foot traffic", value: "Medium"}, {label: "Cost", value: "Free"}]}]} />
<Callout tone="warn" title="Heads up">Check the **oven** at ` + "`180°C`" + ` before the first tray.</Callout>
<Grid minWidth={130}>
  <Box><Text variant="label">Trays</Text><Text variant="title">6</Text></Box>
  <Box><Text variant="label">Helpers</Text><Text variant="title">4</Text></Box>
  <Box variant="outline"><Text variant="label">Tables</Text><Text variant="title">2</Text></Box>
</Grid>
<Actions items={[{label: "Plan the stall", prompt: "Plan the stall", variant: "primary"}, {label: "Copy list", copy: "Trays, tables"}]} />
<Divider />
<Text variant="caption">Prices from [the bakery](https://example.com). Run <Code>make cookies</Code> to start.</Text>
`

type galleryHost struct{ t *ui.Theme }

func (galleryHost) Invalidate()                                  {}
func (galleryHost) HapticSelection(*ui.Context)                  {}
func (galleryHost) HapticSuccess(*ui.Context)                    {}
func (galleryHost) ControlSize(_ *ui.Context, b float32) float32 { return b }
func (galleryHost) GlideAnim() ui.Animation                      { return ui.Animation{} }
func (galleryHost) MotionDisabled(*ui.Context) bool              { return true }
func (galleryHost) FollowUp(string)                              {}
func (h galleryHost) CardHeader(c *ui.Context, key, title, subtitle string, onFullscreen func()) {
	p := kit.Colors(c.Theme().Dark)
	tones := kit.AgentChatTones(1, c.Theme(), p)
	ui.Column(c.Key(key)).FillWidth().Padding(7, 14).Gap(1).Children(func() {
		ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text)
		if subtitle != "" {
			ui.Text(c, subtitle).FontSize(11.5).TextColor(tones.Secondary)
		}
	})
}

type nopHost struct{}

func (nopHost) Act(answerui.Action)               {}
func (nopHost) Schedule(int, time.Duration, bool) {}
func (nopHost) Cancel(int)                        {}
func (nopHost) Log(string, string)                {}

func galleryTester(t *testing.T, sess *answerui.Session, width int, dark bool, fontSize float32) *ui.Tester {
	t.Helper()
	state := &State{}
	view := func(c *ui.Context) {
		// The app's theme takes Kong's palette, as main.go sets it.
		th := *c.Theme()
		p := kit.Colors(th.Dark)
		th.Accent, th.AccentHover, th.AccentPressed, th.AccentText, th.Focus = p.Accent, p.Accent, p.Accent, p.AccentOnSolid, p.Accent
		th.Text, th.Surface, th.Background = p.Text, p.Pane, p.Canvas
		c.SetTheme(&th)
		tones := kit.AgentChatTones(1, &th, p)
		snap := sess.Snapshot()
		ui.Column(c.Key("page")).Fill().Background(p.Pane).Padding(16).Children(func() {
			col := ui.Column(c.Key("answer")).FillWidth().MinWidth(0).Gap(14)
			w := col.Bounds().W
			if w <= 1 {
				w = float32(width) - 32
			}
			col.Children(func() {
				if snap.Render == nil {
					return
				}
				Draw(c, View{
					Host: galleryHost{t: &th}, State: state, T: &th, P: p, Tones: tones, Tx: locales.In("en"),
					MdOpts: &markdown.Options{Theme: markdown.DefaultTheme(&th)}, Width: w,
					Surface: p.Pane, Scale: fontSize / 14, KeyPfx: "g",
					Dispatch: func(id int, arg any) { sess.Dispatch(id, arg) },
				}, snap.Render.Nodes)
			})
		})
	}
	tt := ui.NewTesterWith(view, width, 4200, ui.TesterOptions{Dark: dark})
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	return tt
}

// Two answers of a chat each start with a chart, and a chat can be on the
// screen twice, so charts at the same place of their blocks draw side by side.
func TestChartsAtTheSamePlaceOfTwoAnswers(t *testing.T) {
	sess := answerui.NewSession(nopHost{}, answerui.Budgets{First: 2 * time.Second, Event: time.Second})
	defer sess.Close()
	sess.Update(`<Chart kind="bar" labels={["Mon", "Tue"]} series={[{name: "Cookies", values: [12, 18]}]} />`, false)
	snap := sess.Snapshot()
	if snap.Err != nil || snap.Render == nil {
		t.Fatalf("the chart did not render: %+v", snap)
	}
	states := []*State{{}, {}}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		th := c.Theme()
		p := kit.Colors(th.Dark)
		ui.Row(c).Fill().Children(func() {
			for i, width := range []float32{600, 300} {
				ui.Column(c.Key(fmt.Sprintf("answer-%d", i))).Width(width).Children(func() {
					Draw(c, View{
						Host: galleryHost{t: th}, State: states[i], T: th, P: p, Tones: kit.AgentChatTones(1, th, p), Tx: locales.In("en"),
						MdOpts: &markdown.Options{Theme: markdown.DefaultTheme(th)}, Width: width,
						Surface: p.Pane, Scale: 1, KeyPfx: "g", Dispatch: func(int, any) {},
					}, snap.Render.Nodes)
				})
			}
		})
	}, 900, 400, ui.TesterOptions{})
	for range 3 {
		tt.Frame()
	}
}

func TestGalleryDrawsEveryComponent(t *testing.T) {
	sess := answerui.NewSession(nopHost{}, answerui.Budgets{First: 2 * time.Second, Event: time.Second})
	defer sess.Close()
	sess.Update(galleryBlock, false)
	if snap := sess.Snapshot(); snap.Err != nil {
		t.Fatal(snap.Err)
	}
	out := os.Getenv("ANSWERVIEW_GALLERY")
	for _, width := range []int{320, 393, 760, 1400} {
		for _, dark := range []bool{false, true} {
			for _, size := range []float32{12, 14, 20} {
				tt := galleryTester(t, sess, width, dark, size)
				for _, want := range []string{
					"Weekend in two cities", "Paris", "29°", "$184", "Your name", "Bring a cash float",
					"Price per cookie", "Sell a cookie", "Grace", "Sales", "Bake", "Hall", "Heads up", "Trays",
					"Plan the stall",
				} {
					if !tt.HasText(want) {
						t.Fatalf("width %d dark %v size %v: missing %q; texts=%v", width, dark, size, want, tt.Texts())
					}
				}
				if out != "" {
					writeCropped(t, filepath.Join(out, fmt.Sprintf("w%04d-%s-%02.0f.png", width, map[bool]string{false: "light", true: "dark"}[dark], size)), tt.Image())
				}
			}
		}
	}
	// A press runs the block's handler and the tree follows.
	tt := galleryTester(t, sess, 760, false, 14)
	if err := tt.Click("Sell a cookie"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText("13") {
		t.Fatalf("a press did not reach the block: %v", tt.Texts())
	}
}

// writeCropped saves img cut below its last drawn row.
func writeCropped(t *testing.T, path string, img *image.RGBA) {
	t.Helper()
	if img == nil {
		return
	}
	b := img.Bounds()
	bg := img.RGBAAt(b.Max.X-2, b.Max.Y-2)
	last := b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x += 2 {
			if img.RGBAAt(x, y) != bg {
				last = y
				break
			}
		}
	}
	sub := img.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Max.X, min(b.Max.Y, last+24)))
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, sub); err != nil {
		t.Fatal(err)
	}
}

// bareBlock uses every component with no attributes: each draws something
// sensible or nothing, never a broken layout.
const bareBlock = `<Card>
<Stack><Text>Stack</Text></Stack>
<Row><Text>Row</Text><Badge>Badge</Badge><Avatar>Ann Lee</Avatar><Icon /><Spacer /><Link>Link</Link></Row>
<Grid><Box>Box one</Box><Box>Box two</Box><Box>Box three</Box></Grid>
<Divider />
<Image />
<Code>code</Code>
<Button>Button</Button>
<Input />
<TextArea />
<Select><Option>First</Option><Option>Second</Option></Select>
<Toggle>Toggle</Toggle>
<Checkbox>Checkbox</Checkbox>
<Slider />
<Tabs><Tab>Tab body</Tab><Tab>Second body</Tab></Tabs>
<Segmented><Option>One</Option><Option>Two</Option></Segmented>
<Metric /><Metrics /><Chart /><Table /><List /><Comparison /><Callout>Callout</Callout><Actions />
</Card>`

func TestGalleryBareComponents(t *testing.T) {
	sess := answerui.NewSession(nopHost{}, answerui.Budgets{First: 2 * time.Second, Event: time.Second})
	defer sess.Close()
	sess.Update(bareBlock, false)
	if snap := sess.Snapshot(); snap.Err != nil {
		t.Fatal(snap.Err)
	}
	out := os.Getenv("ANSWERVIEW_GALLERY")
	for _, width := range []int{320, 393, 760, 1400} {
		for _, dark := range []bool{false, true} {
			tt := galleryTester(t, sess, width, dark, 14)
			for _, want := range []string{"Stack", "Row", "Badge", "Box three", "Button", "First", "Toggle", "Checkbox", "Tab body", "One", "Callout"} {
				if !tt.HasText(want) {
					t.Fatalf("width %d dark %v: missing %q; texts=%v", width, dark, want, tt.Texts())
				}
			}
			if out != "" {
				writeCropped(t, filepath.Join(out, fmt.Sprintf("bare-w%04d-%s.png", width, map[bool]string{false: "light", true: "dark"}[dark])), tt.Image())
			}
		}
	}
}
