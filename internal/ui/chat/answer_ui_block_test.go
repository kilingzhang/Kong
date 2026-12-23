package chat

import (
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

// answerUITestHost runs what the app runs on its main thread between the
// test's frames, as the app does between its own.
type answerUITestHost struct {
	*nativeCardTestHost
	mu   sync.Mutex
	main []func()
}

func (h *answerUITestHost) AgentRunOnMain(fn func()) {
	h.mu.Lock()
	h.main = append(h.main, fn)
	h.mu.Unlock()
}

func (h *answerUITestHost) drain() {
	h.mu.Lock()
	fns := h.main
	h.main = nil
	h.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// answerUIHarness renders one answer of the chat, through its Markdown, as
// the timeline does: shown, or scrolled out of the tree.
type answerUIHarness struct {
	ctrl      *Controller
	host      *answerUITestHost
	pv        *PaneView
	tt        *ui.Tester
	text      string
	streaming bool
	shown     bool
	frameTime []time.Duration
}

func newAnswerUIHarness(t *testing.T, w, h float32) *answerUIHarness {
	t.Helper()
	fake := newFakeChatHost()
	host := &answerUITestHost{nativeCardTestHost: newNativeCardTestHost(fake, true, w, h)}
	ctrl, _ := newTestChatController(fake)
	ctrl.Host = host
	blk := &kit.UIBlock{ID: "blk-answer-ui", SessionID: "sess-answer-ui"}
	pv := ctrl.State.EnsurePaneView(blk.ID)
	tx := locales.In("en")
	hr := &answerUIHarness{ctrl: ctrl, host: host, pv: pv, shown: true}
	render := func(c *ui.Context) {
		th := c.Theme()
		opts := ctrl.AgentMarkdownOptions(c, th, pv, blk.ID, "", tx, AgentMarkdownChatStyle)
		ui.Scroll(c.Key("timeline")).Fill().Children(func() {
			ui.Column(c.Key("turns")).FillWidth().Padding(12).Gap(12).Children(func() {
				ui.Text(c, "Earlier turn").FontSize(13)
				if hr.shown {
					ui.Column(c.Key("item-answer-1")).FillWidth().MinWidth(0).Children(func() {
						workbench.RenderMarkdown(c, hr.text, opts, hr.streaming)
					})
				}
			})
		})
	}
	hr.tt = ui.NewTester(render, int(w), int(h))
	t.Cleanup(func() {
		ctrl.answerUI.mu.Lock()
		for _, b := range ctrl.answerUI.blocks {
			b.close()
		}
		ctrl.answerUI.mu.Unlock()
	})
	return hr
}

func (h *answerUIHarness) frame() {
	h.host.drain()
	start := time.Now()
	h.tt.Frame()
	h.frameTime = append(h.frameTime, time.Since(start))
}

// exact reports whether some text of the last frame is exactly s.
func (h *answerUIHarness) exact(s string) bool {
	for _, x := range h.tt.Texts() {
		if x == s {
			return true
		}
	}
	return false
}

// settleExact runs frames until some text is exactly want, or fails.
func (h *answerUIHarness) settleExact(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.frame()
		if h.exact(want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the answer never showed exactly %q; texts=%v", want, h.tt.Texts())
}

// settle runs frames until the answer shows want, or fails.
func (h *answerUIHarness) settle(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.frame()
		if h.tt.HasText(want) {
			h.frame()
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the answer never showed %q; texts=%v", want, h.tt.Texts())
}

const answerUICounter = "Here is a counter:\n\n```kong-ui\n<script>\nconst [n, setN] = useState(3)\n</script>\n<Card title=\"Counter\">\n  <Metric label=\"Count\" value={n} />\n  <Button variant=\"primary\" onPress={() => setN(n + 1)}>Add one</Button>\n  <Slider label=\"Volume\" />\n</Card>\n```\n\nThat is all.\n"

func TestAnswerUIBlockRendersReactsAndKeepsStateOutOfView(t *testing.T) {
	h := newAnswerUIHarness(t, 760, 900)
	h.text = answerUICounter
	h.settle(t, "Add one")
	for _, want := range []string{"Here is a counter:", "Counter", "Count", "3", "That is all."} {
		if !h.exact(want) {
			t.Fatalf("missing %q; texts=%v", want, h.tt.Texts())
		}
	}
	if h.tt.HasText("<Card") || h.tt.HasText("kong-ui") {
		t.Fatalf("the block's source shows; texts=%v", h.tt.Texts())
	}
	if err := h.tt.Click("Add one"); err != nil {
		t.Fatal(err)
	}
	h.settleExact(t, "4")

	// Move the slider: a click on its track sets it there.
	lbl, ok := h.tt.Find("Volume")
	if !ok {
		t.Fatalf("no slider label; texts=%v", h.tt.Texts())
	}
	h.tt.ClickAt(lbl.X+600, lbl.Y+lbl.H+14)
	h.frame()
	moved := ""
	for _, x := range h.tt.Texts() {
		if x != "0" && strings.Trim(x, "0123456789") == "" && x != "4" {
			moved = x
		}
	}
	if moved == "" {
		t.Fatalf("the slider did not move; texts=%v", h.tt.Texts())
	}

	// The answer scrolls out of the timeline's tree, then back.
	h.shown = false
	for i := 0; i < 5; i++ {
		h.frame()
	}
	if h.tt.HasText("Add one") {
		t.Fatal("the answer should be out of the tree")
	}
	h.shown = true
	h.settle(t, "Add one")
	if !h.exact("4") {
		t.Fatalf("the count should survive leaving the tree; texts=%v", h.tt.Texts())
	}
	if !h.exact(moved) {
		t.Fatalf("the slider should keep %s after leaving the tree; texts=%v", moved, h.tt.Texts())
	}
}

func TestAnswerUIBlockShowsTheErrorOfABrokenBlock(t *testing.T) {
	h := newAnswerUIHarness(t, 760, 900)
	h.text = "```kong-ui\n<script>const x = missing.value</script>\n<Text>{x}</Text>\n```\n"
	h.settle(t, "This view could not be shown: ReferenceError: missing is not defined")
	if !h.tt.HasText("<Text>{x}</Text>") {
		t.Fatalf("a block that renders nothing reads as its code; texts=%v", h.tt.Texts())
	}
}

// Replaying an answer token by token, as it streams in, never shows the
// block's raw source, never loses what the person changed, and keeps the
// frames quick.
func TestAnswerUIBlockStreamsTokenByToken(t *testing.T) {
	h := newAnswerUIHarness(t, 760, 1400)
	answer := "Planning the weekend.\n\n```kong-ui\n<script>\nconst [n, setN] = useState(1)\n</script>\n<Card title=\"Weekend\" subtitle=\"Two cities\">\n  <Row>\n    <Box><Text variant=\"heading\">Paris</Text><Text muted>Sunny, 21°</Text></Box>\n    <Box><Text variant=\"heading\">Rome</Text><Text muted>Hot, 29°</Text></Box>\n  </Row>\n  <Metric label=\"Nights\" value={n} />\n  <Button onPress={() => setN(n + 1)}>Add a night</Button>\n  <Table columns={[\"Day\", \"Plan\"]} rows={[[\"Sat\", \"Louvre\"], [\"Sun\", \"Colosseum\"]]} />\n  <Text>Booked for **two**.</Text>\n</Card>\n```\n\nEnjoy the trip.\n"
	// The same answer with its block as plain code is the frame time to
	// compare with.
	base := newAnswerUIHarness(t, 760, 1400)
	base.streaming = true
	plain := tokenize(strings.Replace(answer, "```kong-ui", "```jsx", 1))
	for i := range plain {
		base.text = strings.Join(plain[:i+1], "")
		time.Sleep(4 * time.Millisecond)
		base.frame()
	}
	tokens := tokenize(answer)
	h.streaming = true
	pressed := false
	for i := range tokens {
		h.text = strings.Join(tokens[:i+1], "")
		// Models stream tens of tokens a second; this is several times
		// faster.
		time.Sleep(4 * time.Millisecond)
		h.frame()
		for _, s := range h.tt.Texts() {
			for _, raw := range []string{"<Card", "<Row", "<Box", "<Metric", "<script", "useState", "onPress", "</", "**"} {
				if strings.Contains(s, raw) {
					t.Fatalf("token %d shows raw source %q in %q", i, raw, s)
				}
			}
		}
		if !pressed && h.tt.HasText("Add a night") && strings.Contains(h.text, "<Table") {
			// The person presses while the rest still streams in.
			for j := 0; j < 50 && !h.exact("2"); j++ {
				if err := h.tt.Click("Add a night"); err != nil {
					t.Fatal(err)
				}
				pressed = true
				for k := 0; k < 20 && !h.exact("2"); k++ {
					time.Sleep(2 * time.Millisecond)
					h.frame()
				}
				break
			}
			if !h.exact("2") {
				t.Fatalf("the press while streaming did not land; texts=%v", h.tt.Texts())
			}
		}
	}
	if !pressed {
		t.Fatal("the button never showed while streaming")
	}
	h.streaming = false
	h.settle(t, "Enjoy the trip.")
	h.settle(t, "Colosseum")
	if !h.exact("2") {
		t.Fatalf("the count changed while streaming was lost; texts=%v", h.tt.Texts())
	}
	ui50, ui95, uiMax := percentiles(h.frameTime)
	pl50, pl95, plMax := percentiles(base.frameTime)
	t.Logf("frames while streaming %d tokens: kong-ui p50 %v p95 %v max %v; as plain code p50 %v p95 %v max %v",
		len(tokens), ui50, ui95, uiMax, pl50, pl95, plMax)
	// The timeline's budget is a 60 Hz frame.
	if ui95 > 16*time.Millisecond {
		t.Fatalf("p95 frame %v is past a 60 Hz frame", ui95)
	}
}

func percentiles(d []time.Duration) (p50, p95, maxD time.Duration) {
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2], s[len(s)*95/100], s[len(s)-1]
}

// tokenize cuts text into pieces of a few characters, as a model streams.
func tokenize(text string) []string {
	var out []string
	for i := 0; i < len(text); {
		n := 3 + i%4
		j := min(len(text), i+n)
		for j < len(text) && (text[j]&0xC0) == 0x80 {
			j++
		}
		out = append(out, text[i:j])
		i = j
	}
	return out
}

func TestAnswerUIStoreLetsGoOfOldBlocks(t *testing.T) {
	h := newAnswerUIHarness(t, 400, 400)
	var s answerUIStore
	for i := 0; i < answerUIKeep+5; i++ {
		b := s.block(h.ctrl, uint64(i), "blk")
		b.mu.Lock()
		b.drawn = time.Now().Add(-time.Minute)
		b.mu.Unlock()
	}
	if n := len(s.blocks); n > answerUIKeep {
		t.Fatalf("%d blocks run, want at most %d", n, answerUIKeep)
	}
	fresh := s.block(h.ctrl, 9999, "blk")
	if fresh == nil || len(s.blocks) > answerUIKeep {
		t.Fatalf("blocks = %d", len(s.blocks))
	}
	for _, b := range s.blocks {
		b.close()
	}
}

// A finished block is in place in the first frame that shows it: a chat does
// not open with a gap that fills a frame later.
func TestAnswerUIBlockShowsInItsFirstFrame(t *testing.T) {
	h := newAnswerUIHarness(t, 760, 900)
	h.text = answerUICounter
	h.frame()
	if !h.tt.HasText("Add one") {
		t.Fatalf("the first frame has no card; texts=%v", h.tt.Texts())
	}
	t.Logf("first frame took %v", h.frameTime[0])
}
