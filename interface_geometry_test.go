package main

import (
	"fmt"
	"kong/internal/client/prefs"
	settingsui "kong/internal/ui/settings"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestInterfaceAppearanceResponsiveGeometry(t *testing.T) {
	for _, width := range []int{740, 760, 893} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.settings.Navigate(settingsui.CategoryIndex("appearance"))
			tt := ui.NewTester(a.settingsView, width, 1800)
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing %s", label)
				}
				return r
			}
			close := func(name string, got, want, tol float32) {
				t.Helper()
				if math.Abs(float64(got-want)) > float64(tol) {
					t.Fatalf("%s got %.2f want %.2f (tol %.1f)", name, got, want, tol)
				}
			}

			auto, light, dark := find("Auto"), find("Light"), find("Dark")
			for _, r := range []ui.Rect{auto, light, dark} {
				if r.W <= 40 || r.H <= 40 {
					t.Fatalf("scheme tile unexpectedly small: %+v", r)
				}
				close("scheme width", r.W, auto.W, 0.5)
				close("scheme height", r.H, auto.H, 0.5)
				close("scheme Y", r.Y, auto.Y, 0.5)
			}
			if auto.X < settingsui.SidebarWidth+24 {
				t.Fatalf("first scheme choice overlaps sidebar inset: X=%.2f", auto.X)
			}
			if dark.X+dark.W > float32(width)-24 {
				t.Fatalf("last scheme choice overflows window right inset: right=%.2f width=%d", dark.X+dark.W, width)
			}
			leftMargin := auto.X - (settingsui.SidebarWidth + 1)
			rightMargin := float32(width) - (dark.X + dark.W)
			close("left/right content margin symmetry", leftMargin, rightMargin, 2.0)
			close("scheme gap 1", light.X-auto.X-auto.W, 12, 1.5)
			close("scheme gap 2", dark.X-light.X-light.W, 12, 1.5)

			a.settings.NavigateSubpage("appearance_advanced")
			tt.Frame()
			classic, glass := find("Classic"), find("Glass")
			for _, r := range []ui.Rect{classic, glass} {
				if r.W <= 40 || r.H <= 40 {
					t.Fatalf("style tile unexpectedly small: %+v", r)
				}
				close("style width", r.W, classic.W, 0.5)
				close("style height", r.H, classic.H, 0.5)
				close("style Y", r.Y, classic.Y, 0.5)
			}
			close("style gap", glass.X-classic.X-classic.W, 12, 1.5)
			if glass.X+glass.W > float32(width)-24 {
				t.Fatalf("last style choice overflows window right inset: right=%.2f width=%d", glass.X+glass.W, width)
			}

			a.settings.Navigate(settingsui.CategoryIndex("general"))
			tt.Frame()
			for _, retired := range []string{"Bright", "Twilight"} {
				if _, ok := tt.Find(retired); ok {
					t.Fatalf("retired app icon variant %q is still selectable", retired)
				}
			}
			t.Logf("choices: auto=%+v light=%+v dark=%+v classic=%+v glass=%+v", auto, light, dark, classic, glass)
		})
	}
}

func TestSettingsReferenceChromeGeometry(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Themes = prefs.DefaultThemePreferences()
	a.settings.Navigate(settingsui.CategoryIndex("appearance"))
	tt := ui.NewTester(a.settingsView, 893, 572)
	back, ok := tt.Find("Back")
	if !ok {
		t.Fatal("missing back button")
	}
	forward, ok := tt.Find("Forward")
	if !ok {
		t.Fatal("missing forward button")
	}
	if back.W != 27 || forward.W != 27 || forward.X+forward.W-back.X != 55 {
		t.Fatalf("history track width differs from 55 pt: %+v %+v", back, forward)
	}
	if back.H != 26 || forward.H != 26 {
		t.Fatalf("history buttons do not fit the 26 pt track: %+v %+v", back, forward)
	}
	search, ok := tt.Find("Search Settings")
	if !ok {
		t.Fatal("missing sidebar search input")
	}
	if search.X < 39 || search.X > 44 {
		t.Fatalf("search text inset out of expected range: %+v", search)
	}
	img := tt.Image()
	sidebar, searchFill := img.RGBAAt(175, 30), img.RGBAAt(175, 62)
	if contrast := int(searchFill.R) - int(sidebar.R); contrast < 7 {
		t.Fatalf("search fill lacks elevation over light sidebar: sidebar=%v fill=%v", sidebar, searchFill)
	}
	canvasPixel, card := img.RGBAAt(350, 30), img.RGBAAt(600, 260)
	if card.R <= canvasPixel.R {
		t.Fatalf("light card should sit brighter than content canvas: canvas=%v card=%v", canvasPixel, card)
	}
	darkest := int(card.R)
	for y := 85; y < 290; y++ {
		pixel := img.RGBAAt(600, y)
		darkest = min(darkest, int(pixel.R))
	}
	if contrast := int(card.R) - darkest; contrast < 8 {
		t.Fatalf("separator lacks contrast against card: card=%v darkest=%d", card, darkest)
	}
	historyPixel := img.RGBAAt(int(back.X+3), int(back.Y+3))
	rim := img.RGBAAt(int(back.X+back.W/2), int(back.Y))
	for dy := -1; dy <= 1; dy++ {
		if pixel := img.RGBAAt(int(back.X+back.W/2), int(back.Y)+dy); pixel.R < rim.R {
			rim = pixel
		}
	}
	if int(historyPixel.R)-int(rim.R) < 8 {
		t.Fatalf("history capsule lost its border rim: rim=%v face=%v", rim, historyPixel)
	}
	minX, maxX, minY, maxY := 1000, -1, 1000, -1
	for y := int(back.Y) + 2; y < int(back.Y+back.H)-2; y++ {
		for x := int(back.X) + 2; x < int(back.X+back.W)-2; x++ {
			pixel := img.RGBAAt(x, y)
			if max(pixel.R, pixel.G, pixel.B) < 200 {
				minX, maxX, minY, maxY = min(minX, x), max(maxX, x), min(minY, y), max(maxY, y)
			}
		}
	}
	if w, h := maxX-minX+1, maxY-minY+1; w < 4 || w > 12 || h < 8 || h > 16 {
		t.Fatalf("history chevron bounds unexpected: %dx%d", w, h)
	}
	for y := int(back.Y); y < int(back.Y+back.H); y++ {
		for x := int(back.X); x < int(forward.X+forward.W); x++ {
			pixel := img.RGBAAt(x, y)
			if int(pixel.B)-int(pixel.R) > 60 {
				t.Fatalf("history chevron retained blue bitmap pixels at %d,%d: %v", x, y, pixel)
			}
		}
	}
}
