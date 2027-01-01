package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/streamreveal"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	settingsui "kong/internal/ui/settings"
)

// windowLook is what the user chose for all windows and what views take as it is
// while they are made, next to the look of the window itself (kit.Look).
type windowLook struct {
	Theme      *ui.Theme
	Palette    kit.Palette
	Metrics    kit.UIMetrics
	Language   string
	Material   int
	Mono       string
	Content    float32
	LineHeight float32
	// Guides has the parts of the window show their edges, for developers.
	Guides bool
}

// inWindowLook makes the content of a window: in the theme, the language and the
// animation style of the app, and anew when one of them changes. set gives the
// window what else of its look the app chose.
func (a *app) inWindowLook(set func(), view func(l windowLook)) {
	c := ui.Current()
	live.Sync(func() {
		prefs := c.Preferences()
		light, dark := a.windowTheme(false, prefs).Theme, a.windowTheme(true, prefs).Theme
		switch a.prefs.Interface.Scheme {
		case 1:
			c.SetTheme(light)
		case 2:
			c.SetTheme(dark)
		default:
			c.SetThemes(light, dark)
		}
		c.SetAnimations(a.motion != int(kit.MotionOff))
	})
	ui.Watch(c.Preferences, func(_, _ ui.Preferences) { live.Changed() })
	kit.InLook(func() {
		kit.SetMotionContext(kit.MotionMode(a.motion))
		if set != nil {
			set()
		}
	}, func() {
		ui.InPlaceOn(live.Of(a.windowLook), func(l windowLook) {
			// A new theme or language is no motion: all of it shows at once.
			c.DisableAnimations()
			view(l)
		})
	})
}

// windowLook is the look of the window whose view is being made.
func (a *app) windowLook() windowLook {
	c := ui.Current()
	w := a.windowTheme(c.Theme().Dark, c.Preferences())
	return windowLook{
		Theme: w.Theme, Palette: w.Palette, Metrics: w.Metrics, Language: a.currentLocale(), Material: a.material,
		Mono: a.monoFontFamily(), Content: a.contentFontSize(), LineHeight: a.proseLineHeight(),
		Guides: a.shell().LayoutGuidesOn(),
	}
}

// windowTheme is the chosen light or dark theme for a window on a desktop with
// these settings, with the colors of a theme that is being edited.
func (a *app) windowTheme(dark bool, desktop ui.Preferences) settingsui.WindowTheme {
	return a.subsystems.themes.Window(settingsui.WindowThemeKey{
		Dark: dark, Compact: a.density == 1, Font: a.uiFontFamily(), Desktop: desktop,
		Palette: a.themePalette(dark, kit.Colors(dark)),
	})
}

// currentTheme is the theme of the window, for the parts that draw themselves.
func (a *app) currentTheme() (*ui.Theme, kit.Palette, kit.UIMetrics) {
	l := ui.Untrack(a.windowLook)
	return l.Theme, l.Palette, l.Metrics
}

// streamRevealConfig is how the words of a reply come in.
func (a *app) streamRevealConfig() streamreveal.Config {
	l := a.windowLook()
	primary, secondary, tertiary := kit.PixelAccents(l.Theme.Dark, l.Palette)
	return streamreveal.Config{
		Effect:          a.prefs.Interface.StreamRevealEffect,
		Unit:            a.prefs.Interface.StreamRevealUnit,
		MotionScale:     kit.StreamRevealMotionScale(kit.MotionMode(a.motion)),
		DisableMotion:   a.agentMotionDisabled(),
		Dark:            l.Theme.Dark,
		AccentPrimary:   primary,
		AccentSecondary: secondary,
		AccentTertiary:  tertiary,
	}
}

// invalidateAllWindows has what the windows show follow the state, soon: several
// calls until then are one. It may be called from any goroutine.
func (a *app) invalidateAllWindows() {
	if !a.winLifecycle.runtimeReady || a.shell().Dispatch.DeferInvalidate() || !a.winLifecycle.announcing.CompareAndSwap(false, true) {
		return
	}
	mygo.App.WhenReady(func() {
		a.winLifecycle.announcing.Store(false)
		live.Changed()
	})
}
