package labelmotion

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAgentLabelPartsKeepSharedText(t *testing.T) {
	tests := []struct {
		name   string
		prev   string
		cur    string
		wantOK bool
		prefix string
		suffix string
		oldMid string
		newMid string
	}{
		{
			name:   "one second",
			prev:   "Thinking for 3s",
			cur:    "Thinking for 4s",
			wantOK: true,
			prefix: "Thinking for ",
			suffix: "s",
			oldMid: "3",
			newMid: "4",
		},
		{
			name:   "two digits",
			prev:   "Worked for 59s",
			cur:    "Worked for 60s",
			wantOK: true,
			prefix: "Worked for ",
			suffix: "s",
			oldMid: "59",
			newMid: "60",
		},
		{
			name:   "word change keeps the tail",
			prev:   "Thinking for 3s",
			cur:    "Thought for 3s",
			wantOK: true,
			prefix: "Th",
			suffix: " for 3s",
			oldMid: "inking",
			newMid: "ought",
		},
		{
			name:   "length change",
			prev:   "Thinking for 59s",
			cur:    "Thinking for 1m 0s",
			wantOK: true,
			prefix: "Thinking for ",
			suffix: "s",
			oldMid: "59",
			newMid: "1m 0",
		},
		{
			name:   "unchanged",
			prev:   "Thinking for 3s",
			cur:    "Thinking for 3s",
			wantOK: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prefix, suffix, oldMid, newMid, ok := agentLabelParts(tt.prev, tt.cur)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if prefix != tt.prefix || suffix != tt.suffix || oldMid != tt.oldMid || newMid != tt.newMid {
				t.Fatalf("got %q | %q -> %q | %q, want %q | %q -> %q | %q",
					prefix, oldMid, newMid, suffix, tt.prefix, tt.oldMid, tt.newMid, tt.suffix)
			}
		})
	}
}

func TestSplitAgentLabelTokens(t *testing.T) {
	tests := []struct {
		in   string
		want []Token
	}{
		{"1 command", []Token{{"1", true}, {" command", false}}},
		{"2 commands", []Token{{"2", true}, {" commands", false}}},
		{"for 3s", []Token{{"for ", false}, {"3", true}, {"s", false}}},
		{"59", []Token{{"59", true}}},
	}
	for _, tt := range tests {
		got := SplitTokens(tt.in)
		if len(got) != len(tt.want) {
			t.Fatalf("%q tokens = %+v, want %+v", tt.in, got, tt.want)
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Fatalf("%q token %d = %+v, want %+v", tt.in, i, got[i], tt.want[i])
			}
		}
	}
}

func TestAgentSnapLabelWordBounds(t *testing.T) {
	p, s, o, n, ok := agentLabelParts("Thinking for 3s", "Thought for 3s")
	if !ok {
		t.Fatal("expected parts")
	}
	p, s, o, n = agentSnapLabelWordBounds(p, s, o, n)
	if p != "" || o != "Thinking" || n != "Thought" || s != " for 3s" {
		t.Fatalf("expected full word snap for Thinking->Thought, got %q | %q -> %q | %q", p, o, n, s)
	}

	// Digit ticks must keep the trailing unit ("s") stationary so only the digit rolls.
	p, s, o, n, ok = agentLabelParts("Thinking for 3s", "Thinking for 4s")
	if !ok {
		t.Fatal("expected parts")
	}
	p, s, o, n = agentSnapLabelWordBounds(p, s, o, n)
	if p != "Thinking for " || o != "3" || n != "4" || s != "s" {
		t.Fatalf("expected digit tick to preserve 's' suffix, got %q | %q -> %q | %q", p, o, n, s)
	}
}

var (
	restColor = style.RGBA(238, 240, 248, 0.54)
	accent    = style.Hex("#e07a5f")
)

func running() Style {
	return Style{Color: restColor, Shimmer: true, Highlight: AccentShimmerHighlight(true, restColor, style.Hex("#eef0f8"), accent), Glow: AccentShimmerGlow(true, accent)}
}

// The light starts at the left, reaches the right, and leaves a calm moment
// before it comes again.
func TestShimmerBandLuminousGlowAndCalmBreath(t *testing.T) {
	const width = 60
	at := agentShimmerBandAt(380*time.Millisecond, width, running())
	if !at.active || at.colorAt(4, restColor) == restColor || at.shadowAt(4) == (glow{}) {
		t.Fatal("the left side is dark 380 ms into the sweep")
	}
	if g := at.shadowAt(56); g != (glow{}) {
		t.Fatalf("the letters at the right glow already: %+v", g)
	}
	late := agentShimmerBandAt(1860*time.Millisecond, width, running())
	if w := max(late.weightAt(4), late.weightAt(56)); w > 0.15 {
		t.Fatalf("no calm at the end of the sweep: %.3f", w)
	}
}

func show(text func() string, st func() Style) *ui.Tester {
	return ui.NewTesterWith(func() { RenderMorphLabel("label", text, 13.5, st) }, 240, 48, ui.TesterOptions{Now: time.Unix(0, 0)})
}

func TestStillLabelAsksForNoFrames(t *testing.T) {
	st := running()
	st.DisableMotion = true
	text := ui.NewSignal("Thinking for 3s")
	tt := show(text.Get, func() Style { return st })
	tt.Frame()
	text.Set("Thinking for 4s")
	tt.Frame()
	tt.Frame()
	if tt.FrameRequested() {
		t.Fatal("a label without motion asks for frames")
	}
}

// The light moves over the label, whose text stays what it is, and stands
// still while nobody sees the window.
func TestShimmerRunsOnlyWhereItIsSeen(t *testing.T) {
	const text = "Working 处理中"
	tt := show(func() string { return text }, running)
	first := tt.Image()
	tt.Advance(380 * time.Millisecond)
	if bytes.Equal(first.Pix, tt.Image().Pix) {
		t.Fatal("the light does not move")
	}
	if texts := tt.Texts(); len(texts) != 1 || texts[0] != text {
		t.Fatalf("says %q, want %q", texts, text)
	}
	tt.SetWindowHidden(true)
	tt.Frame()
	tt.Frame()
	if tt.FrameRequested() {
		t.Fatal("a hidden label still asks for frames")
	}
	tt.SetWindowHidden(false)
	shown := tt.Image()
	tt.Advance(380 * time.Millisecond)
	if bytes.Equal(shown.Pix, tt.Image().Pix) {
		t.Fatal("the light does not run again in the window shown again")
	}
}

// part is the picture of the label from x to x+w.
func part(m *image.RGBA, x, w int) []byte {
	var out []byte
	for y := range m.Rect.Dy() {
		i := m.PixOffset(x, y)
		out = append(out, m.Pix[i:i+4*w]...)
	}
	return out
}

// As a second passes, the digit rolls and the words before it stand still.
func TestDigitRollsAndWordsStandStill(t *testing.T) {
	text := ui.NewSignal("Thinking for 3s")
	st := Style{Color: style.RGB(20, 22, 32)}
	tt := show(text.Get, func() Style { return st })
	tt.Frame()
	const words, digit = 78, 24 // where the words end, and the room of the digit
	before := tt.Image()
	text.Set("Thinking for 4s")
	tt.Frame()
	tt.Advance(90 * time.Millisecond)
	mid := tt.Image()
	if !bytes.Equal(part(before, 0, words), part(mid, 0, words)) {
		t.Error("the words moved while the digit changed")
	}
	if bytes.Equal(part(before, words, digit), part(mid, words, digit)) {
		t.Error("the digit does not move")
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	after := tt.Image()
	if fresh := show(text.Get, func() Style { return st }); !bytes.Equal(part(after, 0, 200), part(fresh.Image(), 0, 200)) {
		t.Error("the label after its change does not look like one that says so from the start")
	}
	if tt.FrameRequested() {
		t.Error("it asks for frames once it is done")
	}
}

// The light goes on running while a digit rolls.
func TestLightRunsThroughAChange(t *testing.T) {
	text := ui.NewSignal("Thinking for 3s")
	tt := show(text.Get, running)
	tt.Advance(500 * time.Millisecond)
	text.Set("Thinking for 4s")
	tt.Frame()
	tt.Advance(60 * time.Millisecond)
	a := tt.Image()
	tt.Advance(60 * time.Millisecond)
	b := tt.Image()
	if bytes.Equal(part(a, 0, 50), part(b, 0, 50)) {
		t.Error("the light stands still over the words while the digit rolls")
	}
}
