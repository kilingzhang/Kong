package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

func saveMobileAppearanceSnapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func mobileThemeSwatchButton(t *testing.T, tt *ui.Tester, name string) ui.AccessInfo {
	t.Helper()
	info, ok := tt.AccessByRole(ui.RoleButton, name)
	if !ok || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
		t.Fatalf("missing visible button %q: %v", name, tt.Texts())
	}
	return info
}

func TestMobileAppearancePresetGridAndThemeSelection(t *testing.T) {
	themes, err := BundledThemes()
	if err != nil {
		t.Fatalf("BundledThemes: %v", err)
	}
	host := newFakeHost()
	host.themes = themes
	host.desktop = false
	host.motion = int(kit.MotionOff)
	host.viewport = kit.ViewportProfile{
		WindowW:     390,
		WindowH:     844,
		UsableW:     390,
		UsableH:     844,
		SinglePane:  true,
		PhoneLayout: true,
	}

	ctrl := New(host)
	ctrl.Navigate(CategoryIndex("appearance"))

	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, contentBg, card, _, _, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
		c.Root().Style(s.Background(contentBg))
		ui.ScrollView().Key("mobile-appearance-test-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16)).Children(func() {
				ctrl.showPage(p, card)
			})
		})
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tt.Frame()

	tx := host.Tx()
	if !tt.HasText(tx.MobileAppearancePresetGridHeading()) {
		t.Fatalf("expected %q heading on phone width, texts=%v", tx.MobileAppearancePresetGridHeading(), tt.Texts())
	}
	if !tt.HasText(tx.MobileAppearanceMoreThemes()) {
		t.Fatalf("expected %q toggle on phone width, texts=%v", tx.MobileAppearanceMoreThemes(), tt.Texts())
	}

	starlight := mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Starlight Mist"))
	obsidian := mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Obsidian Dusk"))
	warmClay := mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Warm Clay Light"))
	glacierMint := mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Deep Signal"))

	if starlight.Bounds.Y != obsidian.Bounds.Y || starlight.Bounds.X >= obsidian.Bounds.X {
		t.Fatalf("expected row 1 2x2 order Starlight Mist left of Obsidian Dusk: %+v vs %+v", starlight.Bounds, obsidian.Bounds)
	}
	if warmClay.Bounds.Y != glacierMint.Bounds.Y || warmClay.Bounds.X >= glacierMint.Bounds.X || warmClay.Bounds.Y <= starlight.Bounds.Y {
		t.Fatalf("expected row 2 2x2 order Warm Clay Light left of Deep Signal below row 1: %+v vs %+v", warmClay.Bounds, glacierMint.Bounds)
	}
	if !starlight.Selected || obsidian.Selected {
		t.Fatalf("expected Starlight Mist initially selected, got starlight=%+v obsidian=%+v", starlight, obsidian)
	}
	saveMobileAppearanceSnapshot(t, tt, "mobile-appearance-grid")

	tt.ClickAt(ui.Point{X: obsidian.Bounds.X + obsidian.Bounds.W/2, Y: obsidian.Bounds.Y + obsidian.Bounds.H/2})
	tt.Frame()
	if host.prefs.Interface.Scheme != 2 {
		t.Fatalf("expected dark scheme (2) after selecting Obsidian Dusk, got %d", host.prefs.Interface.Scheme)
	}
	if host.prefs.Themes.DarkID != "obsidian-dusk" {
		t.Fatalf("expected DarkID obsidian-dusk, got %q", host.prefs.Themes.DarkID)
	}
	if ctrl.Window.ThemeStripMode != "dark" {
		t.Fatalf("expected ThemeStripMode dark, got %q", ctrl.Window.ThemeStripMode)
	}
	obsidian = mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Obsidian Dusk"))
	starlight = mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Starlight Mist"))
	if !obsidian.Selected || starlight.Selected {
		t.Fatalf("expected Obsidian Dusk selected after tap, got obsidian=%+v starlight=%+v", obsidian, starlight)
	}
	saveMobileAppearanceSnapshot(t, tt, "mobile-appearance-dark-selected")

	warmClay = mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Warm Clay Light"))
	tt.ClickAt(ui.Point{X: warmClay.Bounds.X + warmClay.Bounds.W/2, Y: warmClay.Bounds.Y + warmClay.Bounds.H/2})
	tt.Frame()
	if host.prefs.Interface.Scheme != 1 || host.prefs.Themes.LightID != "warm-clay-light" || ctrl.Window.ThemeStripMode != "light" {
		t.Fatalf("unexpected light theme state after Warm Clay Light tap: scheme=%d lightID=%q strip=%q",
			host.prefs.Interface.Scheme, host.prefs.Themes.LightID, ctrl.Window.ThemeStripMode)
	}

	moreBtn := mobileThemeSwatchButton(t, tt, tx.MobileAppearanceMoreThemes())
	tt.ClickAt(ui.Point{X: moreBtn.Bounds.X + moreBtn.Bounds.W/2, Y: moreBtn.Bounds.Y + moreBtn.Bounds.H/2})
	tt.Frame()
	mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Paper Harbor"))
}

func TestMobileAppearancePresetGridFallbackThemes(t *testing.T) {
	makeTheme := func(id, name, appearance, bg, fg, cursor string) prefs.AppTheme {
		return prefs.AppTheme{
			ID:         id,
			Name:       name,
			Appearance: appearance,
			Source: prefs.ThemeSource{
				Background:          bg,
				Foreground:          fg,
				Cursor:              cursor,
				CursorText:          "#ffffff",
				SelectionBackground: cursor,
				SelectionForeground: "#ffffff",
			},
		}
	}
	host := newFakeHost()
	host.themes = []prefs.AppTheme{
		makeTheme("alpha-light", "Alpha Light", "light", "#faf8f5", "#1c1917", "#b45309"),
		makeTheme("beta-light", "Beta Light", "light", "#f1f5f9", "#0f172a", "#0284c7"),
		makeTheme("gamma-dark", "Gamma Dark", "dark", "#0f172a", "#e2e8f0", "#38bdf8"),
		makeTheme("delta-dark", "Delta Dark", "dark", "#18181b", "#fafafa", "#f97316"),
	}
	host.motion = int(kit.MotionOff)
	host.viewport = kit.ViewportProfile{WindowW: 420, WindowH: 844, UsableW: 420, UsableH: 844}

	ctrl := New(host)
	ctrl.Navigate(CategoryIndex("appearance"))

	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ctrl.showPage(p, card)
	}, 420, 844, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	tx := host.Tx()
	for _, name := range []string{"Alpha Light", "Beta Light", "Gamma Dark", "Delta Dark"} {
		mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel(name))
	}
	gamma := mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Gamma Dark"))
	tt.ClickAt(ui.Point{X: gamma.Bounds.X + gamma.Bounds.W/2, Y: gamma.Bounds.Y + gamma.Bounds.H/2})
	tt.Frame()
	if host.prefs.Interface.Scheme != 2 || host.prefs.Themes.DarkID != "gamma-dark" {
		t.Fatalf("expected fallback dark selection gamma-dark with scheme 2, got scheme=%d darkID=%q",
			host.prefs.Interface.Scheme, host.prefs.Themes.DarkID)
	}
}

func TestLocalSettingsTargetLabelForMobileIngressFallback(t *testing.T) {
	host := newFakeHost()
	host.desktop = false
	ctrl := New(host)
	tx := locales.In("en")

	if got := ctrl.LocalSettingsTargetLabel(tx); got != tx.GatewayIngressTitle() {
		t.Fatalf("LocalSettingsTargetLabel() on mobile with nil gateway = %q, want %q", got, tx.GatewayIngressTitle())
	}
	for _, raw := range []string{"", "local", "kong", "localhost"} {
		if got := ctrl.LocalSettingsTargetLabelFor(tx, raw); got != tx.GatewayIngressTitle() {
			t.Fatalf("LocalSettingsTargetLabelFor(%q) on mobile = %q, want %q (must never fall back to %q)",
				raw, got, tx.GatewayIngressTitle(), tx.ServerThisDeviceHeading())
		}
	}
	for _, named := range []string{"Mac Studio", "Kong-iPhone"} {
		want := kit.DisplayHostLabel(named)
		if got := ctrl.LocalSettingsTargetLabelFor(tx, named); got != want {
			t.Fatalf("LocalSettingsTargetLabelFor(%q) on mobile = %q, want %q", named, got, want)
		}
	}

	host.desktop = true
	wantDesktop := tx.ServerThisDeviceHeading()
	if runtime.GOOS == "darwin" {
		wantDesktop = tx.SettingsTargetThisMac()
	}
	if got := ctrl.LocalSettingsTargetLabelFor(tx, ""); got != wantDesktop {
		t.Fatalf("LocalSettingsTargetLabelFor empty on desktop = %q, want %q", got, wantDesktop)
	}
}
