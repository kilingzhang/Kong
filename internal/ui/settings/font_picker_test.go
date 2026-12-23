package settings

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// fontsShown is a settings page on a device with a few fonts.
func fontsShown(t *testing.T, host *fakeHost, draw func(s *Controller, c *ui.Context, p kit.Palette, card ui.Color)) (*Controller, *ui.Tester) {
	t.Helper()
	s := New(host)
	s.listFonts = func(done func([]ui.FontFamily)) {
		done([]ui.FontFamily{
			{Name: "Avenir Next"}, {Name: "Courier New", Monospaced: true}, {Name: "Menlo", Monospaced: true}, {Name: "PingFang SC"},
			{Name: "Sarasa Mono SC"}, {Name: "Songti SC"}, {Name: "Wingdings 2"},
		})
	}
	tt := ui.NewTester(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Column(c).FillWidth().Padding(20).Children(func() { draw(s, c, p, card) })
	}, 900, 1100)
	tt.Frame()
	return s, tt
}

func fontsOffered(tt *ui.Tester) (out []string) {
	for range 4 {
		tt.Frame()
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleOption {
			out = append(out, info.Name)
		}
	}
	return out
}

func pickIn(t *testing.T, tt *ui.Tester, setting, font string) {
	t.Helper()
	for _, step := range []struct {
		role ui.Role
		name string
	}{{ui.RolePopUpButton, setting}, {ui.RoleOption, font}} {
		tt.Frame()
		if step.name == "" {
			return
		}
		info, ok := tt.AccessByRole(step.role, step.name)
		if !ok {
			t.Fatalf("no %v %q; texts=%v", step.role, step.name, tt.Texts())
		}
		tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
		tt.Frame()
	}
}

// TestFontPickersOfferWhatIsInstalled: the app's text gets the device's fonts,
// those that read well first, code only fonts for code, and the terminal the
// code font on top. Fonts that draw signs are nobody's.
func TestFontPickersOfferWhatIsInstalled(t *testing.T) {
	t.Parallel()
	host, tx := newFakeHost(), locales.In("en")
	_, tt := fontsShown(t, host, func(s *Controller, c *ui.Context, p kit.Palette, _ ui.Color) { s.renderTypographyAdvancedRows(c, p) })
	pickIn(t, tt, tx.TypographyUIFont(), "")
	want := []string{tx.FontSystem(), "Avenir Next", "PingFang SC", "Songti SC", "Avenir Next", "Courier New", "Menlo", "PingFang SC", "Sarasa Mono SC", "Songti SC"}
	if got := fontsOffered(tt); !slices.Equal(got, want) || !tt.HasText(tx.FontSuggested()) {
		t.Fatalf("the text's fonts are %q, want %q", got, want)
	}
	tt.Type("s")
	if got := fontsOffered(tt); !slices.Equal(got, []string{tx.FontSystem(), "Sarasa Mono SC", "Songti SC", "PingFang SC"}) {
		t.Fatalf("searching for s finds %q", got)
	}
	tt.Type("ong")
	if got := fontsOffered(tt); !slices.Equal(got, []string{"Songti SC"}) {
		t.Fatalf("searching finds %q", got)
	}
	tt.Key(0, ui.KeyEnter)
	if got := fontsOffered(tt); host.prefs.Interface.FontFamily != "Songti SC" || len(got) != 0 {
		t.Fatalf("Return picked %q, still offering %q", host.prefs.Interface.FontFamily, got)
	}

	pickIn(t, tt, tx.TypographyMonoFont(), "")
	if got, want := fontsOffered(tt), []string{tx.FontSystem(), "Courier New", "Menlo", "Sarasa Mono SC"}; !slices.Equal(got, want) {
		t.Fatalf("the fonts for code are %q, want %q", got, want)
	}
	// From the choice, which is the system's font, down to the first one.
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := host.prefs.Interface.MonoFontFamily; got != "Courier New" {
		t.Fatalf("Down and Return picked %q", got)
	}
}

func TestTheTerminalHasTheCodeFontUnlessPicked(t *testing.T) {
	t.Parallel()
	host, tx := newFakeHost(), locales.In("en")
	_, tt := fontsShown(t, host, func(s *Controller, c *ui.Context, p kit.Palette, card ui.Color) {
		s.terminalAdvancedSection(c, p, card, true)
	})
	pickIn(t, tt, tx.TerminalFontFamily(), "")
	if got, want := fontsOffered(tt), []string{tx.FontSameAsCode(), tx.FontSystem(), "Courier New", "Menlo", "Sarasa Mono SC"}; !slices.Equal(got, want) {
		t.Fatalf("the terminal's fonts are %q, want %q", got, want)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	pickIn(t, tt, tx.TerminalFontFamily(), tx.FontSystem())
	if got := host.prefs.Terminal.FontFamily; got != kit.SystemCodeFont {
		t.Fatalf("the system's font is kept as %q", got)
	}
	pickIn(t, tt, tx.TerminalFontFamily(), tx.FontSameAsCode())
	if got := host.prefs.Terminal.FontFamily; got != "" {
		t.Fatalf("the code font is kept as %q", got)
	}
}

// TestAFontTheDeviceLacksIsSaid: a choice from another device stays, and the
// setting says what is used here instead.
func TestAFontTheDeviceLacksIsSaid(t *testing.T) {
	t.Parallel()
	host, tx := newFakeHost(), locales.In("en")
	host.prefs.Interface.FontFamily, host.prefs.Interface.MonoFontFamily = "Inter", "Fira Code, Menlo"
	_, tt := fontsShown(t, host, func(s *Controller, c *ui.Context, p kit.Palette, _ ui.Color) { s.renderTypographyAdvancedRows(c, p) })
	tt.Frame()
	if !tt.HasText(tx.FontMissingFmt("Inter")) || tt.HasText(tx.FontMissingFmt("Fira Code")) {
		t.Fatalf("texts=%v", tt.Texts())
	}
	// "SF Mono" is how the system's font used to be kept.
	host.prefs.Interface.FontFamily, host.prefs.Interface.MonoFontFamily = "", "SF Mono"
	tt.Frame()
	if info, _ := tt.AccessByRole(ui.RolePopUpButton, tx.TypographyMonoFont()); info.Description != tx.FontSystem() || !tt.HasText(tx.TypographyMonoFontDesc()) {
		t.Fatalf("SF Mono shows as %q; texts=%v", info.Description, tt.Texts())
	}
}
