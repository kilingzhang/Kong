package main

import (
	shellui "kong/internal/ui/shell"
	"fmt"
	"kong/internal/client/prefs"
	settingsui "kong/internal/ui/settings"
	"kong/resources"
	"sync"
)

import (
	"bytes"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
)

func TestAppIconAssetsAndCaching(t *testing.T) {
	dockVariants := []string{
		shellui.AppIconDefaultLight,
		shellui.AppIconDefaultDark,
	}
	type sample struct {
		center color.NRGBA
		ring   color.NRGBA
	}
	samples := make(map[string]sample, len(dockVariants))
	for _, variant := range dockVariants {
		data := shellui.AppIconDockData(variant)
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s dock decode: %v", variant, err)
		}
		if b := img.Bounds(); b.Dx() != 1024 || b.Dy() != 1024 {
			t.Fatalf("%s dock bounds=%v want 1024x1024", variant, b)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Fatalf("%s dock exterior corner alpha=%d want 0", variant, a)
		}
		if _, _, _, a := img.At(512, 512).RGBA(); a == 0 {
			t.Fatalf("%s dock center is transparent", variant)
		}
		ringCore := color.NRGBAModel.Convert(img.At(310, 520)).(color.NRGBA)
		if got := color.NRGBAModel.Convert(img.At(304, 520)).(color.NRGBA); got != ringCore {
			t.Fatalf("%s tile (-7,0) core not crisp flat at (304,520)=%v vs (310,520)=%v", variant, got, ringCore)
		}
		if got := color.NRGBAModel.Convert(img.At(304, 514)).(color.NRGBA); got != ringCore {
			t.Fatalf("%s tile (-7,0) core not crisp flat at (304,514)=%v vs (310,520)=%v", variant, got, ringCore)
		}
		if got := color.NRGBAModel.Convert(img.At(317, 520)).(color.NRGBA); got == ringCore {
			t.Fatalf("%s tile (-7,0) missing recessed groove at (317,520)=%v", variant, got)
		}
		samples[variant] = sample{
			center: color.NRGBAModel.Convert(img.At(512, 512)).(color.NRGBA),
			ring:   ringCore,
		}
		if appIconBadge(variant) != appIconBadge(variant) {
			t.Fatalf("%s badge bitmap is not cached", variant)
		}
	}
	for i := range dockVariants {
		for j := i + 1; j < len(dockVariants); j++ {
			a, b := dockVariants[i], dockVariants[j]
			if samples[a] == samples[b] {
				t.Fatalf("dock variants %s and %s have identical sampled pixels: %+v", a, b, samples[a])
			}
		}
	}

	previewVariants := []string{
		shellui.AppIconDefaultLight,
		shellui.AppIconDefaultDark,
	}
	for _, variant := range previewVariants {
		path := "appicons/" + variant + "@preview.png"
		if appIconBitmap(path) != appIconBitmap(path) {
			t.Fatalf("%s preview bitmap is not cached", variant)
		}
		data, err := resources.AppIcons.ReadFile(path)
		if err != nil {
			t.Fatalf("%s preview read: %v", variant, err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s preview decode: %v", variant, err)
		}
		if b := img.Bounds(); b.Dx() != 256 || b.Dy() != 256 {
			t.Fatalf("%s preview bounds=%v want 256x256", variant, b)
		}
	}

	for _, variant := range dockVariants {
		data, err := resources.AppIcons.ReadFile("appicons/" + variant + "@badge.png")
		if err != nil {
			t.Fatalf("%s badge read: %v", variant, err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s badge decode: %v", variant, err)
		}
		if b := img.Bounds(); b.Dx() != 128 || b.Dy() != 128 {
			t.Fatalf("%s badge bounds=%v want 128x128", variant, b)
		}
	}
}

func TestAppIconFollowsAppliedPalette(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Scheme = 1
	initial := a.shell().CurrentAppIcon()
	if a.shell().RefreshThemedAppIcon() || a.shell().CurrentAppIcon() != initial {
		t.Fatal("unchanged palette replaced the app icon")
	}
	warm, ok := a.findTheme("warm-clay-light")
	if !ok {
		t.Fatal("missing bundled warm light theme")
	}
	a.selectTheme(warm)
	themed := a.shell().CurrentAppIcon()
	if themed.Palette.Dark || themed.Palette.Primary == initial.Palette.Primary ||
		bytes.Equal(themed.Dock, initial.Dock) || bytes.Equal(themed.Tray, initial.Tray) || themed.Badge == initial.Badge {
		t.Fatal("changing the applied light palette did not replace every rendition")
	}
	custom := prefs.CloneTheme(warm)
	custom.ID = "custom-icon-test"
	custom.Source.Cursor = "#16b39c"
	custom.CSSVariables = nil
	a.prefs.Themes.Custom = []prefs.AppTheme{custom}
	a.selectTheme(custom)
	if got := a.shell().CurrentAppIcon().Palette.Primary; got != ui.Hex("#16b39c") {
		t.Fatalf("custom palette icon accent = %v", got)
	}
}

func TestAppIconInteractionAndMotionOff(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 1800)

	for _, retired := range []string{"Bright", "Twilight"} {
		if _, ok := tt.Find(retired); ok {
			t.Fatalf("retired app icon variant %q is still selectable", retired)
		}
	}
	a.motion = 2
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.prefs.Interface.Scheme = 2
	a.preferencesChanged()
	if !a.shell().CurrentAppIcon().Palette.Dark {
		t.Fatal("Dark scheme ignored while Reduce Motion is enabled")
	}

	// IconLocation normalization and Menu bar only footnote in both locales under Reduce Motion.
	p := prefs.DefaultInterfacePreferences()
	p.IconLocation = ""
	p.Normalize()
	if p.IconLocation != "Dock and menu bar" {
		t.Fatalf("empty IconLocation normalized to %q", p.IconLocation)
	}
	p.IconLocation = "Invalid"
	p.Normalize()
	if p.IconLocation != "Dock and menu bar" {
		t.Fatalf("invalid IconLocation normalized to %q", p.IconLocation)
	}

	a.prefs.Interface.IconLocation = "Menu bar only"
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if _, ok := tt.Find(a.msg().InterfaceMenuBarOnlyNote()); !ok {
		t.Fatalf("missing zh-Hans menu-bar-only footnote %q", a.msg().InterfaceMenuBarOnlyNote())
	}
	a.prefs.Interface.Language = "en"
	tt.Frame()
	if _, ok := tt.Find(a.msg().InterfaceMenuBarOnlyNote()); !ok {
		t.Fatalf("missing en menu-bar-only footnote %q", a.msg().InterfaceMenuBarOnlyNote())
	}
	a.prefs.Interface.IconLocation = "Dock and menu bar"
	tt.Frame()
	if _, ok := tt.Find(a.msg().InterfaceMenuBarOnlyNote()); ok {
		t.Fatalf("expected menu-bar-only footnote hidden after switching back to Dock and menu bar")
	}
}

func TestAppIconSettingsAndTrayHeadlessSnapshots(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	savePNG := func(name string, imgBytes []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".png"), imgBytes, 0644); err != nil {
			t.Fatal(err)
		}
	}

	type settingsCase struct {
		name         string
		lang         string
		scheme       int
		dark         bool
		themeID      string
		iconLocation string
		motion       int
		reduce       bool
		width        int
	}
	cases := []settingsCase{
		{name: "appicon-zh-light-893", lang: "zh-Hans", scheme: 1, width: 893},
		{name: "appicon-zh-menubar-only-893", lang: "zh-Hans", scheme: 1, iconLocation: "Menu bar only", width: 893},
		{name: "appicon-en-light-893", lang: "en", scheme: 1, width: 893},
		{name: "appicon-en-warm-893", lang: "en", scheme: 1, themeID: "warm-clay-light", width: 893},
		{name: "appicon-en-dark-893", lang: "en", scheme: 2, dark: true, width: 893},
		{name: "appicon-zh-narrow-740", lang: "zh-Hans", scheme: 1, width: 740},
		{name: "appicon-zh-motion-off", lang: "zh-Hans", scheme: 1, motion: 2, reduce: true, width: 893},
	}
	for _, tc := range cases {
		a := newApp()
		a.prefs.Interface.Language = tc.lang
		a.prefs.Interface.Scheme = tc.scheme
		if tc.themeID != "" {
			a.prefs.Themes.LightID = tc.themeID
		}
		if tc.iconLocation != "" {
			a.prefs.Interface.IconLocation = tc.iconLocation
		}
		a.motion = tc.motion
		a.settings.Navigate(settingsui.CategoryIndex("general"))
		tt := testpreview.NewTester(t, a.settingsView, tc.width, 572)
		tt.SetDark(tc.dark)
		tt.SetPreferences(ui.Preferences{ReduceMotion: tc.reduce})
		tt.Frame()
		wantLabel := "动态"
		if tc.lang == "en" {
			wantLabel = "Dynamic"
		}
		for range 4 {
			if r, ok := tt.Find(wantLabel); ok && r.Y >= 50 && r.Y+r.H <= 572 {
				break
			}
			tt.Scroll(float32(tc.width-120), 300, 0, 300)
			tt.Frame()
		}
		if r, ok := tt.Find(wantLabel); !ok || r.Y < 50 || r.Y+r.H > 572 {
			t.Fatalf("%s: App Icon section not visible in scrolled viewport (ok=%v bounds=%+v)", tc.name, ok, r)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		savePNG(tc.name, buf.Bytes())
	}

	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "tray-panel-default-light", dark: false},
		{name: "tray-panel-default-dark", dark: true},
	} {
		a := newApp()
		a.prefs.Interface.Language = "zh-Hans"
		if tc.dark {
			a.prefs.Interface.Scheme = 2
		} else {
			a.prefs.Interface.Scheme = 1
		}
		a.shell().AppIcon.SystemDark = tc.dark
		tt := testpreview.NewTester(t, a.shell().TrayPanelView, shellui.TrayPanelWidth, shellui.TrayPanelRootHeight)
		tt.SetDark(tc.dark)
		tt.Frame()
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		savePNG(tc.name, buf.Bytes())
	}

	savePNG("tray-themed-icon", newApp().shell().CurrentAppIcon().Tray)
}

var appIconBitmapCache sync.Map

// appIconBadge returns the crisp 128px full-bleed squircle bitmap for tray headers.
func appIconBadge(variant string) *ui.Bitmap {
	return appIconBitmap("appicons/" + variant + "@badge.png")
}

func appIconBitmap(path string) *ui.Bitmap {
	if cached, ok := appIconBitmapCache.Load(path); ok {
		return cached.(*ui.Bitmap)
	}
	data, err := resources.AppIcons.ReadFile(path)
	if err != nil {
		panic(fmt.Sprintf("app icon bitmap %q is not bundled: %v", path, err))
	}
	bitmap, err := ui.DecodeBitmap(data)
	if err != nil {
		panic(fmt.Sprintf("decode app icon bitmap %q: %v", path, err))
	}
	existing, _ := appIconBitmapCache.LoadOrStore(path, bitmap)
	return existing.(*ui.Bitmap)
}
