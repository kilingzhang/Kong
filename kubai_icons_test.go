package main

import (
	"bytes"
	"image/png"
	"testing"
)

func TestKubaiIconsRetainColorAndTransparency(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"server", "app-window", "palette", "terminal", "keyboard", "plug", "bell", "globe", "hammer", "settings", "search", "arrow-left", "arrow-right", "sidebar", "monitor", "circle-plus", "clock", "hourglass", "triangle-alert", "circle-check", "play", "circle-x", "sliders", "speaker"} {
		data, err := kubaiAssets.ReadFile("resources/kubai/" + name + "@3x.png")
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 96 || img.Bounds().Dy() != 96 {
			t.Fatalf("%s: wrong resolution", name)
		}
		colored, transparent := false, false
		for y := 0; y < 96; y++ {
			for x := 0; x < 96; x++ {
				r, g, b, a := img.At(x, y).RGBA()
				if a == 0 {
					transparent = true
				}
				if a > 10000 && (r != g || g != b) {
					colored = true
				}
			}
		}
		if !colored || !transparent {
			t.Fatalf("%s: missing icon colors or transparent background", name)
		}
		if kubaiIcon(name) != kubaiIcon(name) {
			t.Fatalf("%s bitmap is not cached", name)
		}
	}
	if kubaiIcon("themes") != kubaiIcon("palette") {
		t.Fatal("theme icon alias differs")
	}
}

func TestKubaiIconStatusAliases(t *testing.T) {
	t.Parallel()
	for alias, canonical := range map[string]string{"working": "clock", "blocked": "hourglass", "error": "triangle-alert", "done": "circle-check", "close": "circle-x", "configuration": "sliders", "sound": "speaker"} {
		if kubaiIcon(alias) != kubaiIcon(canonical) {
			t.Fatalf("wrong status alias %s", alias)
		}
	}
}
