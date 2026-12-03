package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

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
	t.Parallel()
	themes, err := BundledThemes()
	if err != nil {
		t.Fatalf("BundledThemes: %v", err)
	}
	host := newFakeHost()
	host.themes = themes
	host.desktop = false
	host.touch = true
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

	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, contentBg, card, _, _, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
		c.Root().Background(contentBg)
		ui.Scroll(c.Key("mobile-appearance-test-scroll")).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(16).Children(func() {
				ctrl.RenderBody(c, p, card)
			})
		})
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tt.Frame()

	tx := host.Msg()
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
	if !starlight.Checked || obsidian.Checked {
		t.Fatalf("expected Starlight Mist initially selected, got starlight=%+v obsidian=%+v", starlight, obsidian)
	}
	saveMobileAppearanceSnapshot(t, tt, "mobile-appearance-grid")

	tt.ClickAt(obsidian.Bounds.X+obsidian.Bounds.W/2, obsidian.Bounds.Y+obsidian.Bounds.H/2)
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
	if !obsidian.Checked || starlight.Checked {
		t.Fatalf("expected Obsidian Dusk selected after tap, got obsidian=%+v starlight=%+v", obsidian, starlight)
	}
	saveMobileAppearanceSnapshot(t, tt, "mobile-appearance-dark-selected")

	warmClay = mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Warm Clay Light"))
	tt.ClickAt(warmClay.Bounds.X+warmClay.Bounds.W/2, warmClay.Bounds.Y+warmClay.Bounds.H/2)
	tt.Frame()
	if host.prefs.Interface.Scheme != 1 || host.prefs.Themes.LightID != "warm-clay-light" || ctrl.Window.ThemeStripMode != "light" {
		t.Fatalf("unexpected light theme state after Warm Clay Light tap: scheme=%d lightID=%q strip=%q",
			host.prefs.Interface.Scheme, host.prefs.Themes.LightID, ctrl.Window.ThemeStripMode)
	}

	moreBtn := mobileThemeSwatchButton(t, tt, tx.MobileAppearanceMoreThemes())
	tt.ClickAt(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
	tt.Frame()
	mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Paper Harbor"))
}

func TestMobileAppearancePresetGridFallbackThemes(t *testing.T) {
	t.Parallel()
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

	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ctrl.RenderBody(c, p, card)
	}, 420, 844, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	tx := host.Msg()
	for _, name := range []string{"Alpha Light", "Beta Light", "Gamma Dark", "Delta Dark"} {
		mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel(name))
	}
	gamma := mobileThemeSwatchButton(t, tt, tx.ThemesSelectLabel("Gamma Dark"))
	tt.ClickAt(gamma.Bounds.X+gamma.Bounds.W/2, gamma.Bounds.Y+gamma.Bounds.H/2)
	tt.Frame()
	if host.prefs.Interface.Scheme != 2 || host.prefs.Themes.DarkID != "gamma-dark" {
		t.Fatalf("expected fallback dark selection gamma-dark with scheme 2, got scheme=%d darkID=%q",
			host.prefs.Interface.Scheme, host.prefs.Themes.DarkID)
	}
}

func TestPhonePopoverOrSheetUnderlayProgress(t *testing.T) {
	t.Parallel()
	open := false
	motionMode := kit.MotionSnappy
	var lastProg float32
	var sheetShown bool

	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.SetWorkspacePresentation(c, true, false, false)
		kit.SetMotionContext(c, motionMode)
		p := kit.Colors(c.Theme().Dark)
		root := ui.Column(c.Key("sheet-underlay-test-root")).Fill().Padding(24).Children(func() {
			anchor := ui.ButtonBase(c.Key("open-sheet-btn")).Size(140, 44).Label("Open Sheet")
			anchor.OnClick(func() { open = true })
			kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
				Key:       "test-underlay-sheet",
				Open:      &open,
				Title:     "Test Sheet",
				SheetBg:   p.SurfaceRaised,
				BorderCol: p.Border,
			}, func(panel ui.Element, sheet bool) {
				ui.Box(c).FillWidth().Height(220).Children(func() {
					ui.Text(c, "Sheet Content")
				})
			})
		})
		lastProg = kit.MaxPhoneModalUnderlayProgress(c)
		sheetShown = kit.PhoneSheetShown(c, "test-underlay-sheet")
		kit.ApplyCupertinoUnderlayTransform(c, root, lastProg)
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})

	tt.Frame()
	if lastProg != 0 || sheetShown {
		t.Fatalf("expected zero underlay progress before open, got prog=%v shown=%v", lastProg, sheetShown)
	}

	open = true
	for i := 0; i < 30; i++ {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
	}
	if !sheetShown || lastProg < 0.95 || lastProg > 1.0 {
		t.Fatalf("expected underlay progress ~1 while sheet open, got prog=%v shown=%v", lastProg, sheetShown)
	}

	tt.Key(0, ui.KeyEscape)
	for i := 0; i < 40; i++ {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if !sheetShown && lastProg == 0 {
			break
		}
	}
	if open || sheetShown || lastProg != 0 {
		t.Fatalf("expected underlay progress cleared after Escape dismiss, got open=%v shown=%v prog=%v", open, sheetShown, lastProg)
	}

	// Verify immediate cleanup when motion is Off.
	motionMode = kit.MotionOff
	open = true
	tt.Frame()
	if !sheetShown || lastProg != 1 {
		t.Fatalf("expected immediate underlay progress 1 with motion off, got prog=%v shown=%v", lastProg, sheetShown)
	}
	open = false
	tt.Frame()
	if sheetShown || lastProg != 0 {
		t.Fatalf("expected immediate underlay progress 0 after close with motion off, got shown=%v prog=%v", sheetShown, lastProg)
	}
}

func TestPhonePopoverOrSheetUnmountedCallerClearsUnderlay(t *testing.T) {
	t.Parallel()
	open := true
	mountSheet := true
	var lastProg float32

	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.SetWorkspacePresentation(c, true, false, false)
		kit.SetMotionContext(c, kit.MotionSnappy)
		p := kit.Colors(c.Theme().Dark)
		root := ui.Column(c.Key("sheet-unmount-test-root")).Fill().Padding(24).Children(func() {
			anchor := ui.ButtonBase(c.Key("open-unmount-sheet-btn")).Size(140, 44).Label("Open Sheet")
			if mountSheet {
				kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
					Key:       "test-unmount-sheet",
					Open:      &open,
					Title:     "Unmount Sheet",
					SheetBg:   p.SurfaceRaised,
					BorderCol: p.Border,
				}, func(panel ui.Element, sheet bool) {
					ui.Box(c).FillWidth().Height(220).Children(func() {
						ui.Text(c, "Sheet Content")
					})
				})
			}
		})
		lastProg = kit.MaxPhoneModalUnderlayProgress(c)
		kit.ApplyCupertinoUnderlayTransform(c, root, lastProg)
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})

	for i := 0; i < 30; i++ {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
	}
	if lastProg < 0.95 {
		t.Fatalf("expected underlay progress ~1 while mounted sheet open, got %v", lastProg)
	}

	mountSheet = false
	tt.Frame()
	if lastProg != 0 {
		t.Fatalf("expected underlay progress to reset immediately to 0 when caller unmounts, got %v", lastProg)
	}
}

func TestPhoneModalUnderlayTwoPassFreezeAndSettledCache(t *testing.T) {
	open := true
	lastProg := float32(-1)
	frozenEarly := false
	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.BeginPhoneModalUnderlayFrame(c)
		// Backdrop rendered early (before PhonePopoverOrSheet runs) checks prevEntries via MobileBackdropFrozen.
		frozenEarly = kit.MobileBackdropFrozen(c)
		root := ui.Box(c).Fill()
		root.Children(func() {
			btn := ui.ButtonBase(c.Key("underlay-anchor-2")).Label("anchor")
			kit.PhonePopoverOrSheet(c, btn, kit.PhonePopoverSheetOpts{
				Key:   "settled-underlay-sheet",
				Open:  &open,
				Title: "Models",
			}, func(panel ui.Element, sheet bool) {
				ui.Box(c).Size(200, 120)
			})
		})
		lastProg = kit.MaxPhoneModalUnderlayProgress(c)
		kit.ApplyCupertinoUnderlayTransform(c, root, lastProg)
	}, 402, 874, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})

	for i := 0; i < 30; i++ {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
	}
	if !frozenEarly {
		t.Fatal("expected MobileBackdropFrozen to stay true on subsequent frame passes for early-rendered backdrops")
	}
	if lastProg < 0.999 {
		t.Fatalf("expected settled sheet underlay progress == 1 so backdrop stays cached, got %v", lastProg)
	}
	saveMobileAppearanceSnapshot(t, tt, "settled-sheet-underlay-402")
}

func TestPhonePopoverOrSheetDefaultDragHeaderHeightIgnoresContentDrag(t *testing.T) {
	t.Parallel()
	open := true
	drag := func(tt *ui.Tester, x0, y0, x1, y1 float32) {
		tt.FingerDown(x0, y0)
		tt.Frame()
		for i := 1; i <= 8; i++ {
			u := float32(i) / 8
			tt.Advance(20 * time.Millisecond)
			tt.FingerMove(x0+(x1-x0)*u, y0+(y1-y0)*u)
			tt.Frame()
		}
		tt.FingerUp(x1, y1)
		for range 8 {
			tt.Advance(25 * time.Millisecond)
			tt.Frame()
		}
	}

	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.SetWorkspacePresentation(c, true, false, false)
		kit.SetMotionContext(c, kit.MotionOff)
		p := kit.Colors(c.Theme().Dark)
		root := ui.Box(c.Key("drag-hdr-default-root")).Fill()
		root.Children(func() {
			anchor := ui.ButtonBase(c.Key("drag-hdr-anchor")).Size(120, 44).Label("Anchor")
			kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
				Key:       "default-hdr-sheet",
				Open:      &open,
				Title:     "Default Drag Header",
				SheetBg:   p.SurfaceRaised,
				BorderCol: p.Border,
			}, func(panel ui.Element, sheet bool) {
				ui.ButtonBase(c.Key("sheet-hdr-target")).FillWidth().Height(32).Label("Sheet Header Target")
				ui.Column(c).FillWidth().Padding(80, 0, 0, 0).Children(func() {
					ui.ButtonBase(c.Key("sheet-body-target")).FillWidth().Height(180).Label("Sheet Body Target")
				})
			})
		})
	}, 402, 874, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})

	tt.Frame()
	tt.Frame()

	bodyBtn, ok := tt.AccessByRole(ui.RoleButton, "Sheet Body Target")
	if !ok {
		t.Fatalf("missing Sheet Body Target inside phone sheet; texts=%v", tt.Texts())
	}
	drag(tt, bodyBtn.Bounds.X+bodyBtn.Bounds.W/2, bodyBtn.Bounds.Y+bodyBtn.Bounds.H/2,
		bodyBtn.Bounds.X+bodyBtn.Bounds.W/2, bodyBtn.Bounds.Y+bodyBtn.Bounds.H/2+200)
	if !open {
		t.Fatal("vertical downward drag inside sheet body below default 56pt header unexpectedly dismissed PhonePopoverOrSheet")
	}

	hdrBtn, ok := tt.AccessByRole(ui.RoleButton, "Sheet Header Target")
	if !ok {
		t.Fatalf("missing Sheet Header Target inside phone sheet; texts=%v", tt.Texts())
	}
	// Drag down from just above the content top (within the 56pt sheet header/handle strip).
	dragStartY := max(float32(12), hdrBtn.Bounds.Y-12)
	drag(tt, hdrBtn.Bounds.X+hdrBtn.Bounds.W/2, dragStartY,
		hdrBtn.Bounds.X+hdrBtn.Bounds.W/2, dragStartY+220)
	if open {
		t.Fatal("expected downward drag inside default 56pt sheet header strip to dismiss PhonePopoverOrSheet")
	}
}

func TestLocalSettingsTargetLabelForMobileIngressFallback(t *testing.T) {
	t.Parallel()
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

