package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

func TestAppearanceStreamRevealSettingsAndPreview(t *testing.T) {
	host := newFakeHost()
	host.desktop = true
	host.motion = int(kit.MotionNatural)
	host.prefs.Interface.Motion = int(kit.MotionNatural)
	host.prefs.Interface.StreamRevealEffect = prefs.StreamRevealSoftEdge
	host.prefs.Interface.StreamRevealUnit = prefs.StreamRevealUnitAuto
	ctrl := New(host)

	tt := ui.NewTester(func() {
		kit.InLook(func() { kit.SetMotionContext(kit.MotionMode(host.motion)) }, func() {
			p := kit.Colors(false)
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(18)).Children(func() {
				ctrl.openPage().appearanceAdvancedSubpage(p, p.Pane)
			})
		})
	}, 760, 720)

	// Switch to Decode via chip click and verify pref persists + preview animates and settles.
	tt.Click("Decode")
	tt.Advance(250 * time.Millisecond)
	if host.prefs.Interface.StreamRevealEffect != prefs.StreamRevealDecode {
		t.Fatalf("expected StreamRevealEffect=%q after clicking Decode, got %q", prefs.StreamRevealDecode, host.prefs.Interface.StreamRevealEffect)
	}
	midPix := append([]byte(nil), tt.Image().Pix...)

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		outPath := filepath.Join(dir, "settings_stream_reveal_decode.png")
		f, err := os.Create(outPath)
		if err != nil {
			t.Fatalf("create %s: %v", outPath, err)
		}
		_ = png.Encode(f, tt.Image())
		_ = f.Close()
	}

	// Settle preview cleanly (zero pending animation frames at rest).
	for i := 0; i < 200 && tt.FrameRequested(); i++ {
		tt.Advance(16 * time.Millisecond)
	}
	if tt.FrameRequested() {
		t.Fatal("expected stream reveal preview to stop requesting frames once settled")
	}
	settledPix := tt.Image().Pix
	differs := false
	for i := range midPix {
		if midPix[i] != settledPix[i] {
			differs = true
			break
		}
	}
	if !differs {
		t.Fatal("expected active settings preview frame to differ visibly from settled state")
	}

	// Switch chunk unit to Phrase.
	tt.Click("Phrase")
	if host.prefs.Interface.StreamRevealUnit != prefs.StreamRevealUnitPhrase {
		t.Fatalf("expected StreamRevealUnit=%q after clicking Phrase, got %q", prefs.StreamRevealUnitPhrase, host.prefs.Interface.StreamRevealUnit)
	}

	// Turning global Animation Style off must freeze preview with zero frames.
	host.motion = int(kit.MotionOff)
	host.prefs.Interface.Motion = int(kit.MotionOff)
	tt.Frame()
	if _, ok := tt.Find(host.Tx().StreamRevealDisabledByMotion()); !ok {
		t.Fatal("expected disabled notice when global Animation Style is Off")
	}
}
