package labelmotion

import (
	"bytes"
	"testing"
	"time"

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

func TestShimmerBandLuminousGlowAndCalmBreath(t *testing.T) {
	base := ui.RGBA(238, 240, 248, 0.54)
	accent := ui.Hex("#e07a5f")
	hi := AccentShimmerHighlight(true, base, ui.Hex("#eef0f8"), accent)
	glow := AccentShimmerGlow(true, accent)

	var leftShadow, rightShadow ui.TextShadow
	var leftCol, rightCol ui.Color
	var restWeight float32

	tt := ui.NewTester(func(c *ui.Context) {
		style := Style{Shimmer: true, Highlight: hi, Glow: glow}
		band := newAgentShimmerBand(c, "Thinking", 13.5, style)
		if !band.active {
			return
		}
		// Sample left edge ('T') vs right edge ('g') vs rest phase.
		leftCol = band.colorAt(4, base)
		rightCol = band.colorAt(56, base)
		leftShadow = band.shadowAt(4)
		rightShadow = band.shadowAt(56)
		restWeight = max(band.weightAt(4), band.weightAt(56))
	}, 240, 48)

	// Align Tester's clock to a clean ShimmerPeriod boundary so the phase checks
	// are deterministic regardless of wall-clock startup time.
	if rem := time.Duration(tt.Now().UnixNano() % int64(ShimmerPeriod)); rem != 0 {
		if rem < 0 {
			rem += ShimmerPeriod
		}
		tt.Advance(ShimmerPeriod - rem)
	}

	// Align deterministically to 380ms into the 2000ms ShimmerPeriod regardless of
	// wall-clock start time so the test is never timing-flaky.
	advanceToPhase := func(target time.Duration) {
		rem := time.Duration(tt.Now().UnixNano() % int64(ShimmerPeriod))
		if rem < 0 {
			rem += ShimmerPeriod
		}
		delta := target - rem
		if delta <= 0 {
			delta += ShimmerPeriod
		}
		tt.Advance(delta)
		tt.Frame()
	}

	advanceToPhase(380 * time.Millisecond)
	if leftCol == base {
		t.Fatalf("expected left side to illuminate near 380ms")
	}
	if leftShadow == (ui.TextShadow{}) {
		t.Fatalf("expected glowing TextShadow on illuminated left letters")
	}
	if rightShadow != (ui.TextShadow{}) {
		t.Fatalf("expected unlit right letters to cast zero glow shadow, got %+v", rightShadow)
	}
	_ = rightCol

	// Advance to 1860ms (inside the calm breath beat): both ends should be quiet.
	advanceToPhase(1860 * time.Millisecond)
	if restWeight > 0.15 {
		t.Fatalf("expected calm resting breath near end of cycle, got peak weight %.3f", restWeight)
	}

	// RenderMorphLabel with DisableMotion must schedule zero animation frames.
	ttOff := ui.NewTester(func(c *ui.Context) {
		RenderMorphLabel(c, "lbl-off", "Thinking", 13.5, base, Style{
			DisableMotion: true,
			Shimmer:       true,
			Highlight:     hi,
			Glow:          glow,
		})
	}, 240, 48)
	ttOff.Frame()
	if ttOff.FramePending() {
		t.Fatalf("RenderMorphLabel must not schedule frames when DisableMotion=true")
	}
}

func TestShimmerRepaintsWithoutRebuilding(t *testing.T) {
	builds := 0
	reduceMotion := false
	base := ui.RGBA(238, 240, 248, 0.54)
	accent := ui.Hex("#e07a5f")
	const label = "Working 处理中"
	tt := ui.NewTesterWith(func(c *ui.Context) {
		builds++
		RenderMorphLabel(c, "running", label, 13.5, base, Style{
			DisableMotion: reduceMotion,
			Shimmer:       true,
			Highlight:     AccentShimmerHighlight(true, base, ui.Hex("#eef0f8"), accent),
			Glow:          AccentShimmerGlow(true, accent),
		})
	}, 240, 48, ui.TesterOptions{Now: time.Unix(0, 0)})
	first := tt.Image()
	initialBuilds := builds
	tt.Advance(380 * time.Millisecond)
	if builds != initialBuilds || bytes.Equal(first.Pix, tt.Image().Pix) {
		t.Fatal("the shimmer should change pixels without rebuilding the label")
	}
	if texts := tt.Texts(); len(texts) != 1 || texts[0] != label {
		t.Fatalf("text during shimmer = %q, want %q", texts, label)
	}

	tt.SetWindowHidden(true)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("the hidden label should stop requesting repaints")
	}
	tt.SetWindowHidden(false)
	restored := tt.Image()
	tt.Advance(380 * time.Millisecond)
	if bytes.Equal(restored.Pix, tt.Image().Pix) {
		t.Fatal("the shimmer should resume after the window is shown")
	}

	reduceMotion = true
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("the label should stop requesting repaints with motion disabled")
	}
}
