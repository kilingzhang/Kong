package main

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
)

// debugOutlinePixels counts the blue MyGo's Debug pass paints around every
// element, which the guides share with the padding and margin colors.
func debugOutlinePixels(img image.Image) int {
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			if bl>>8 > 190 && r>>8 < 130 && g>>8 > 100 && g>>8 < 200 {
				n++
			}
		}
	}
	return n
}

func hasTextWith(tt *testpreview.Tester, substr string) bool {
	for _, text := range tt.Texts() {
		if strings.Contains(text, substr) {
			return true
		}
	}
	return false
}

func TestLayoutGuidesOutlineAndHud(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	if tt.HasText("Layout Guides") {
		t.Fatal("layout guides are on by default")
	}
	base := debugOutlinePixels(tt.Image())

	a.prefs.Developer.LayoutGuides = true
	tt.Frame()
	if !tt.HasText("Layout Guides") {
		t.Fatal("guides are on but the HUD is missing")
	}
	for _, want := range []string{"Content", "Padding", "Margin", "Move the pointer over a pane to read its size."} {
		if !tt.HasText(want) {
			t.Fatalf("missing guides HUD text %q: %q", want, tt.Texts())
		}
	}
	on := debugOutlinePixels(tt.Image())
	if on < base+200 {
		t.Fatalf("debug outlines added %d blue pixels to %d, too few to be visible", on-base, base)
	}

	a.prefs.Developer.LayoutGuides = false
	tt.Frame()
	if tt.HasText("Layout Guides") {
		t.Fatal("the HUD stayed after the guides were turned off")
	}
	if off := debugOutlinePixels(tt.Image()); off > base+50 {
		t.Fatalf("debug outlines stayed after the guides were turned off: %d vs %d", off, base)
	}
}

func TestLayoutGuidesHoverNamesPaneAndSize(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Developer.LayoutGuides = true
	tt := newTester(t, a)
	tt.Move(700, 300)
	tt.Frame()
	if hasTextWith(tt, a.msg().LayoutGuidesIdle()) {
		t.Fatalf("no pane under the pointer in HUD: %q", tt.Texts())
	}
	if !tt.HasText("Agent Session") {
		t.Fatalf("expected hovered Agent Session pane label in HUD: %q", tt.Texts())
	}
	if !hasTextWith(tt, " at ") || !hasTextWith(tt, " × ") {
		t.Fatalf("the HUD does not report hovered pane size/position: %q", tt.Texts())
	}
}

func TestLayoutGuidesShortcutToggles(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	tt.Key(ui.Alt|ui.Super, ui.KeyL)
	tt.Frame()
	if !a.prefs.Developer.LayoutGuides || !tt.HasText("Layout Guides") {
		t.Fatal("the shortcut did not turn the guides on")
	}
	tt.Key(ui.Alt|ui.Super, ui.KeyL)
	tt.Frame()
	if a.prefs.Developer.LayoutGuides || tt.HasText("Layout Guides") {
		t.Fatal("the shortcut did not turn the guides off")
	}
}

func TestLayoutGuidesLabsSwitch(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := testpreview.NewTester(t, a.settingsView, 893, 1200)
	tt.Frame()
	click(t, tt, "System & Creation")
	a.settings.NavigateSubpage("system_advanced")
	tt.Frame()
	if !tt.HasText("Layout Guides") {
		t.Fatalf("the System & Creation page does not offer layout guides: %q", tt.Texts())
	}
}
