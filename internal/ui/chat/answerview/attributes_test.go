package answerview

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"kong/internal/genui/answerui"
)

// A list used to leave out what its style had no place for, without a word:
// a badge and a status of a kv, a value of a timeline, both of a checklist.
func TestEveryListShowsAllOfItsItems(t *testing.T) {
	for _, variant := range []string{"kv", "timeline", "checklist"} {
		for _, width := range []int{393, 760} {
			sess := answerui.NewSession(nopHost{}, answerui.Budgets{First: 2 * time.Second, Event: time.Second})
			sess.Update(`<List variant="`+variant+`">
  <ListItem title="Oven" subtitle="Two trays" value="180 °C" badge="New" status="Heating" tone="warning" />
  <ListItem title="Flour" value="2 kg" />
  <ListItem title="Eggs" badge="Free range" />
  <ListItem title="Milk" status="Sold out" tone="negative" />
</List>`, false)
			if snap := sess.Snapshot(); snap.Err != nil {
				t.Fatal(snap.Err)
			}
			tt := galleryTester(t, sess, width, false, 14)
			for _, want := range []string{
				"Oven", "Two trays", "180 °C", "New", "Heating", "Flour", "2 kg", "Eggs", "Free range", "Milk", "Sold out",
			} {
				if !tt.HasText(want) {
					t.Errorf("a %s list at width %d leaves out %q: %v", variant, width, want, tt.Texts())
				}
			}
			sess.Close()
		}
	}
}

func TestStackAlignsWhatItHolds(t *testing.T) {
	for _, content := range []string{`<Text>Short</Text>`, `<Row><Badge>Tag</Badge></Row>`, `<Badge>Tag</Badge>`} {
		left := func(align string) int {
			return inkBounds(blockTester(t, `<Stack align="`+align+`">`+content+`</Stack>`).Image()).Min.X
		}
		start, center, end := left("start"), left("center"), left("end")
		if start > 40 || center < 300 || center > 400 || end < 650 {
			t.Errorf("%s starts at %d, %d and %d of 760", content, start, center, end)
		}
	}
}

func TestIconSizes(t *testing.T) {
	height := func(size string) int {
		return inkBounds(blockTester(t, `<Icon name="settings" size="`+size+`" />`).Image()).Dy()
	}
	if sm, md, lg := height("sm"), height("md"), height("lg"); sm >= md || md >= lg {
		t.Fatalf("icons are %d, %d and %d high", sm, md, lg)
	}
}

func TestPasswordInputHidesWhatIsTyped(t *testing.T) {
	pixels := func(kind, value string) *image.RGBA {
		return blockTester(t, `<Input type="`+kind+`" label="Key" value="`+value+`" onChange={() => {}} />`).Image()
	}
	if !samePixels(pixels("password", "iiii"), pixels("password", "WWWW")) {
		t.Fatal("a password's letters show")
	}
	if samePixels(pixels("text", "iiii"), pixels("text", "WWWW")) {
		t.Fatal("plain text must show")
	}
}

func TestPreviewWarnsOfCheckedOutsideAChecklist(t *testing.T) {
	const want = `<List> shows checked only with variant="checklist".`
	for variant, warns := range map[string]bool{"kv": true, "timeline": true, "checklist": false} {
		res, err := Preview(answerui.PreviewRequest{
			Source: `<List variant="` + variant + `"><ListItem title="Flour" checked /></List>`, Width: 393,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(strings.Join(res.Warnings, "\n"), want); got != warns {
			t.Errorf("%s: warnings %q", variant, res.Warnings)
		}
	}
}

// inkBounds holds every pixel of img that is not its background.
func inkBounds(img *image.RGBA) image.Rectangle {
	var ink image.Rectangle
	b := img.Bounds()
	paper := img.RGBAAt(b.Min.X, b.Min.Y)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y) != paper {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return ink
}

// The guide names a warning tone, which half the components drew in gray:
// they knew it only as "warn".
func TestEveryToneShowsInEveryComponent(t *testing.T) {
	for name, block := range map[string]string{
		"Text":           `<Text tone="TONE">Hot</Text>`,
		"Badge":          `<Badge tone="TONE">Hot</Badge>`,
		"Icon":           `<Icon name="warning" tone="TONE" />`,
		"Metric":         `<Metric label="Oven" value="180" delta="+20" tone="TONE" />`,
		"Metrics":        `<Metrics items={[{label: "Oven", value: "180", delta: "+20", tone: "TONE"}]} />`,
		"kv value":       `<List variant="kv"><ListItem title="Oven" value="180" tone="TONE" /></List>`,
		"kv status":      `<List variant="kv"><ListItem title="Oven" status="Hot" tone="TONE" /></List>`,
		"timeline":       `<List variant="timeline"><ListItem title="Oven" status="Hot" tone="TONE" /></List>`,
		"checklist":      `<List variant="checklist"><ListItem title="Oven" status="Hot" tone="TONE" /></List>`,
		"Callout":        `<Callout tone="TONE" title="Oven">Hot</Callout>`,
		"rich Callout":   `<Callout tone="TONE" title="Oven"><Button>Off</Button></Callout>`,
		"Chart bars":     `<Chart kind="bar" labels={["a", "b"]} series={[{name: "Oven", values: [1, 2], tone: "TONE"}]} />`,
		"Chart lines":    `<Chart kind="line" labels={["a", "b"]} series={[{name: "Oven", values: [1, 2], tone: "TONE"}]} />`,
		"Chart progress": `<Chart kind="progress" labels={["a"]} series={[{name: "Oven", values: [40], tone: "TONE"}]} />`,
	} {
		draw := func(tone string) *image.RGBA {
			return blockTester(t, strings.ReplaceAll(block, "TONE", tone)).Image()
		}
		// The colors of toneColor in the light theme.
		for tone, col := range map[string]color.RGBA{
			"positive": {0, 152, 60, 255}, "negative": {216, 44, 40, 255}, "warning": {184, 120, 0, 255},
		} {
			if !hasColor(draw(tone), col) {
				t.Errorf("%s has no %s color", name, tone)
			}
		}
	}
}

// hasColor reports whether a pixel of img is col, or nearly, as at the edges
// of letters.
func hasColor(img *image.RGBA, col color.RGBA) bool {
	near := func(a, b uint8) bool { return max(a, b)-min(a, b) < 40 }
	for i := 0; i+3 < len(img.Pix); i += 4 {
		if near(img.Pix[i], col.R) && near(img.Pix[i+1], col.G) && near(img.Pix[i+2], col.B) {
			return true
		}
	}
	return false
}

func samePixels(a, b *image.RGBA) bool {
	return a.Bounds() == b.Bounds() && string(a.Pix) == string(b.Pix)
}
