package voice

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func picture(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	tt.Frame()
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// The message box on a phone turns into a bar while it writes down what is
// said, whose clock goes on by itself.
func TestDictationBarFollowsTheDictation(t *testing.T) {
	c := New(&fakeHost{stateDir: t.TempDir()})
	tx := locales.In("en")
	shown := live.Of(func() bool { return c.IsDictating("b1") })
	tt := ui.NewTester(func() {
		p := kit.Colors(kit.IsDark())
		ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Background(p.Pane)).Children(func() {
			ui.Show(shown, func() {
				c.RenderMobileDictationToolbar(ToolbarArgs{Palette: p, Surf: kit.AgentSurfaces(1, kit.Theme(), p), Tones: kit.AgentChatTones(0, kit.Theme(), p), Tx: tx, BlockID: "b1", BarHeight: live.Just[float32](40)})
			})
			c.RenderComposerDictationError(DictationErrorArgs{Palette: p, Surf: kit.AgentSurfaces(1, kit.Theme(), p), Tx: tx, BlockID: "b1"})
		})
	}, 390, 90)
	tt.Frame()
	set := func(phase Phase) {
		t.Helper()
		c.Dictation.BlockID, c.Dictation.Phase = "b1", phase
		live.Changed()
		tt.Advance(time.Second)
		tt.Frame()
	}
	set(PhasePreparing)
	if !tt.HasText(tx.AgentVoicePreparing()) {
		t.Fatalf("preparing it shows %q", tt.Texts())
	}
	c.Dictation.DictationStartedAt = time.Unix(1_000_000, 0)
	set(PhaseRecording)
	picture(t, tt, "voice-bar-recording")
	tt.Advance(3 * time.Second)
	tt.Frame()
	if !tt.HasText("00:05") {
		t.Fatalf("the clock stands still: %q", tt.Texts())
	}
	c.Dictation.DictationElapsed = 3 * time.Second
	set(PhaseTranscribing)
	if !tt.HasText(tx.AgentVoiceTranscribing()) || !tt.HasText("00:03") {
		t.Fatalf("writing it down it shows %q", tt.Texts())
	}
	picture(t, tt, "voice-bar-transcribing")
	c.Dictation.ErrorCode, c.Dictation.ErrorAction = ErrNoSpeech, ErrActionRetry
	set(PhaseError)
	if !tt.HasText(tx.AgentVoiceErrNoSpeech()) || !tt.HasText(tx.AgentRetryAction()) {
		t.Fatalf("failed, it shows %q", tt.Texts())
	}
	picture(t, tt, "voice-error")
	if err := tt.Click(tx.NotifDismiss()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(tt.Texts()) != 0 {
		t.Fatalf("dismissed, it still shows %q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("reads nothing follows: %v", u)
	}
}

// Away from the message box a pill at the edge stands for the dictation. It
// opens with a tap, and goes with what it stands for.
func TestVoicePillOpensAndGoes(t *testing.T) {
	c := New(&fakeHost{stateDir: t.TempDir()})
	tx := locales.In("en")
	c.Dictation.BlockID, c.Dictation.Phase = "b1", PhaseRecording
	c.Dictation.DictationStartedAt = time.Unix(1_000_000, 0)
	tt := ui.NewTester(func() {
		p := kit.Colors(kit.IsDark())
		ui.ZStack().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Pane)).Children(func() { c.RenderMobileFloatingVoicePill(p) })
	}, 390, 300)
	tt.Frame()
	picture(t, tt, "voice-pill")
	small, ok := tt.Find(tx.MobileVoiceExpandPill())
	if !ok {
		t.Fatalf("no pill in %q", tt.Texts())
	}
	if err := tt.Click(tx.MobileVoiceExpandPill()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tt.Frame()
	picture(t, tt, "voice-pill-open")
	back, ok := tt.Find(tx.MobileVoiceReturnToThread())
	if !ok || back.W <= small.W || !tt.HasText(tx.AgentVoiceDictating()) {
		t.Fatalf("opened, it shows %q, %v after %v", tt.Texts(), back, small)
	}
	if err := tt.Click(tx.AgentVoiceCancelDictation()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(tt.Texts()) != 0 || c.Dictation.FloatingExpanded {
		t.Fatalf("cancelled, it shows %q, open %v", tt.Texts(), c.Dictation.FloatingExpanded)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("reads nothing follows: %v", u)
	}
}
