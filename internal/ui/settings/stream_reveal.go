package settings

import (
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/client/prefs"
	"kong/internal/streamreveal"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// revealSampleLasts is how long the sample text takes to be written at the
// calmest animation style.
const revealSampleLasts = 1350 * time.Millisecond

// revealUnits are the parts text comes in by, in the order they are offered in.
var revealUnits = []string{prefs.StreamRevealUnitAuto, prefs.StreamRevealUnitLetter, prefs.StreamRevealUnitWord, prefs.StreamRevealUnitPhrase}

// revealSample is a text that shows how replies come in.
type revealSample struct {
	// runs counts how often it was written, the last time from at on.
	runs int
	at   time.Time
	// motion is the animation style it knows of.
	motion int
}

func (r *revealSample) play(now time.Time) {
	r.runs++
	r.at = now
}

// renderStreamRevealSettings is how the text of replies comes in, with a sample
// that plays by itself as the page opens and whenever something of it changes.
func (s *page) renderStreamRevealSettings(p kit.Palette) {
	c, tx, st := ui.Current(), s.host.Tx(), &s.reveal
	f := &s.host.Prefs().Interface
	_, _, _, motion, _ := s.host.AppearanceMirrors()
	still := kit.MotionContextDisabled()
	live.Sync(func() {
		if st.motion == *motion && st.runs > 0 {
			return
		}
		st.motion = *motion
		if !still && !c.Instant() {
			st.play(c.Now())
		}
	})
	choose := func(to *string, value string) {
		*to = value
		st.play(c.Now())
		s.host.PreferencesChanged()
	}

	kit.SettingsRule(p)
	ui.Column().Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(8)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
			ui.Text(tx.InterfaceStreamReveal()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
			ui.Text(tx.InterfaceStreamRevealDesc()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
		})
		s.revealEffects(p, func(effect string) { choose(&f.StreamRevealEffect, effect) })
	})

	kit.SettingsRule(p)
	kit.SettingsRow(p, tx.InterfaceStreamRevealUnit(), "", func() {
		segments("interface-stream-reveal-unit", tx.InterfaceStreamRevealUnit(), func() int {
			return max(0, slices.Index(revealUnits, prefs.NormalizeStreamRevealUnit(f.StreamRevealUnit)))
		}, func(i int) { choose(&f.StreamRevealUnit, revealUnits[i]) },
			tx.StreamRevealUnitAuto(), tx.StreamRevealUnitLetter(), tx.StreamRevealUnitWord(), tx.StreamRevealUnitPhrase()).
			Style(style.MinWidth(s.roomFor(190, 290, 96)))
	})

	off := live.Of(func() bool { return prefs.NormalizeStreamRevealEffect(f.StreamRevealEffect) == prefs.StreamRevealOff })
	ui.Row().Style(style.Width(style.Fill), style.Margin(0, 0, 8, 0), style.Padding(10, 12), style.Gap(10), style.Radius(10), style.Background(p.SurfaceSubtle), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		s.revealText(p)
		replay := ui.ButtonBase().Key("interface-stream-reveal-replay").Label(tx.StreamRevealReplay()).Disabled(live.Of(func() bool { return still || off() })).
			Style(style.Height(26), style.Padding(0, 10), style.Radius(7), style.NoShrink(true), style.Background(p.Pane), style.BorderWidth(1), style.BorderColor(p.Border), style.TextColor(p.Text),
				kit.Hovered(style.Background(p.Hover)), style.Disabled(style.Background(p.Pane), style.TextColor(p.Muted)))
		replay.Children(func() {
			ui.Text(tx.StreamRevealReplay()).Style(style.FontSize(kit.FontLabel), style.SingleLine(true))
		})
		kit.ApplyTouchPressScale(replay, .96, still)
		replay.OnClick(func() { st.play(c.Now()) })
	})
}

func (s *page) revealEffects(p kit.Palette, choose func(effect string)) {
	tx, f := s.host.Tx(), &s.host.Prefs().Interface
	ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(8)).Children(func() {
		for _, opt := range []struct{ effect, label string }{
			{prefs.StreamRevealSoftEdge, tx.StreamRevealSoftEdge()},
			{prefs.StreamRevealBlurIn, tx.StreamRevealBlurIn()},
			{prefs.StreamRevealDecode, tx.StreamRevealDecode()},
			{prefs.StreamRevealPixelTrail, tx.StreamRevealPixelTrail()},
			{prefs.StreamRevealRise, tx.StreamRevealRise()},
			{prefs.StreamRevealOff, tx.StreamRevealOff()},
		} {
			chosen := live.Of(func() bool { return prefs.NormalizeStreamRevealEffect(f.StreamRevealEffect) == opt.effect })
			btn := ui.ButtonBase().Key("interface-stream-reveal-"+opt.effect).Label(opt.label).AccessSelected(chosen).
				Style(style.Height(28), style.Padding(0, 11), style.Radius(8), style.BorderWidth(1), style.BorderColor(p.Border), style.Background(p.SurfaceSubtle), style.TextColor(p.Text),
					kit.Hovered(style.Background(p.Hover)),
					kit.Holds(chosen, style.Background(p.Accent.Alpha(.12)), style.BorderColor(p.Accent.Alpha(.55)), style.TextColor(p.Accent)))
			btn.Children(func() {
				ui.Text(opt.label).Style(style.FontSize(kit.FontBody), style.SingleLine(true), kit.Holds(chosen, style.FontWeight(kit.WeightStrong)))
			})
			kit.ApplyTouchPressScale(btn, .96, kit.MotionContextDisabled())
			btn.OnClick(func() { choose(opt.effect) })
		}
	})
}

// revealText is the sample, written anew with every run.
func (s *page) revealText(p kit.Palette) {
	f := &s.host.Prefs().Interface
	type run struct {
		effect, unit string
		motion, runs int
	}
	_, _, _, motion, _ := s.host.AppearanceMirrors()
	ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
		ui.DynamicOn(live.Of(func() run {
			return run{prefs.NormalizeStreamRevealEffect(f.StreamRevealEffect), prefs.NormalizeStreamRevealUnit(f.StreamRevealUnit), *motion, s.reveal.runs}
		}), func(r run) {
			s.revealRun(p, r.effect, r.unit, kit.StreamRevealMotionScale(kit.MotionMode(r.motion)))
		})
	})
}

func (s *page) revealRun(p kit.Palette, effect, unit string, scale float32) {
	tx, still, off := s.host.Tx(), kit.MotionContextDisabled(), effect == prefs.StreamRevealOff
	if still && !off {
		ui.Text(tx.StreamRevealDisabledByMotion()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
		return
	}
	cfg := streamreveal.Config{Effect: effect, Unit: unit, MotionScale: scale, DisableMotion: off, Dark: kit.IsDark()}
	cfg.AccentPrimary, cfg.AccentSecondary, cfg.AccentTertiary = kit.PixelAccents(cfg.Dark, p)
	whole := tx.StreamRevealPreviewText()
	lasts := revealSampleLasts.Seconds() / float64(max(scale, 1))
	// said is what is written by now, and whether more comes.
	said := func(now time.Time) (string, bool) {
		gone := max(0, now.Sub(s.reveal.at).Seconds())
		if off || s.reveal.runs == 0 || gone >= lasts {
			return whole, false
		}
		return streamreveal.PreviewStreamSource(whole, .08+.92*gone/lasts, cfg), true
	}
	text, more := said(ui.Current().Now())
	src, writing := ui.NewSignal(text), ui.NewSignal(more)
	if more {
		ui.OnFrame(func(f ui.Frame) bool {
			text, more := said(f.Now)
			src.Set(text)
			writing.Set(more)
			return more
		})
	}
	streamreveal.RenderWith(src.Get, writing.Get, streamreveal.Options{
		Config: func() streamreveal.Config { return cfg },
		Markdown: &markdown.Options{Theme: &markdown.Theme{
			Font: kit.TextFont(s.host.Prefs().Interface.FontFamily), CodeFont: s.host.MonoFontFamily(),
			FontSize: kit.FontBody, LineHeight: 1.5,
			Text: p.Text, Strong: p.Text, Code: p.Text, CodeBackground: p.Text.Alpha(0.08), Link: p.Accent,
		}},
	})
}
