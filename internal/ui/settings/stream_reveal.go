package settings

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/client/prefs"
	"kong/internal/streamreveal"
	"kong/internal/ui/kit"
	"kong/locales"
)

type streamRevealPreviewKey struct{}

type streamRevealPreviewState struct {
	autoPlayed   bool
	initedMotion bool
	lastMotion   int
	seq          int
	startAt      time.Time
}

func (s *Controller) renderStreamRevealSettings(
	c *ui.Context, p kit.Palette, tx locales.Messages,
	usableW float32, mMotion *int, onChange func(),
) {
	f := &s.host.Prefs().Interface
	curEffect := prefs.NormalizeStreamRevealEffect(f.StreamRevealEffect)
	curUnit := prefs.NormalizeStreamRevealUnit(f.StreamRevealUnit)
	disableMotion := s.host.MotionDisabled(c)
	previewSt := ui.Local(c.Root(), streamRevealPreviewKey{}, func() streamRevealPreviewState {
		return streamRevealPreviewState{}
	})
	triggerPreview := func() {
		previewSt.seq++
		previewSt.startAt = c.Now()
	}
	if !previewSt.initedMotion {
		previewSt.initedMotion = true
		previewSt.lastMotion = *mMotion
	} else if previewSt.lastMotion != *mMotion {
		previewSt.lastMotion = *mMotion
		if !disableMotion {
			triggerPreview()
		}
	}
	if !previewSt.autoPlayed && !disableMotion && c != nil && !c.Instant() {
		previewSt.autoPlayed = true
		triggerPreview()
	}

	kit.SettingsRule(c, p)
	ui.Column(c).FillWidth().Padding(10, 0).Gap(8).Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, tx.InterfaceStreamReveal()).FontSize(kit.FontBody).TextColor(p.Text)
			ui.Text(c, tx.InterfaceStreamRevealDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		s.renderStreamRevealEffectChips(c, p, tx, curEffect, disableMotion, func(next string) {
			f.StreamRevealEffect = next
			triggerPreview()
			onChange()
		})
	})

	kit.SettingsRule(c, p)
	unitSeg := streamRevealUnitToSegIndex(curUnit)
	kit.SettingsRow(c, p, tx.InterfaceStreamRevealUnit(), "", func() {
		seg := kit.SettingsSegmented(
			c, c.Key("interface-stream-reveal-unit"),
			kit.MotionMode(*mMotion),
			&unitSeg,
			tx.StreamRevealUnitAuto(),
			tx.StreamRevealUnitLetter(),
			tx.StreamRevealUnitWord(),
			tx.StreamRevealUnitPhrase(),
		).MinWidth(min(290, max(190, usableW-96))).Label(tx.InterfaceStreamRevealUnit())
		seg.OnChange(func() {
			f.StreamRevealUnit = segIndexToStreamRevealUnit(unitSeg)
			triggerPreview()
			onChange()
		})
	})

	s.renderStreamRevealPreview(c, p, tx, streamRevealPreviewOpts{
		effect:        curEffect,
		unit:          curUnit,
		motion:        *mMotion,
		disableMotion: disableMotion,
		state:         previewSt,
		onReplay:      triggerPreview,
	})
}

type streamRevealPreviewOpts struct {
	effect        string
	unit          string
	motion        int
	disableMotion bool
	state         *streamRevealPreviewState
	onReplay      func()
}

func (s *Controller) renderStreamRevealEffectChips(
	c *ui.Context, p kit.Palette, tx locales.Messages,
	curEffect string, disableMotion bool, onSelect func(string),
) {
	effects := []struct {
		id    string
		label string
	}{
		{prefs.StreamRevealSoftEdge, tx.StreamRevealSoftEdge()},
		{prefs.StreamRevealBlurIn, tx.StreamRevealBlurIn()},
		{prefs.StreamRevealDecode, tx.StreamRevealDecode()},
		{prefs.StreamRevealPixelTrail, tx.StreamRevealPixelTrail()},
		{prefs.StreamRevealRise, tx.StreamRevealRise()},
		{prefs.StreamRevealOff, tx.StreamRevealOff()},
	}
	ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
		for _, opt := range effects {
			opt := opt
			selected := curEffect == opt.id
			btn := ui.ButtonBase(c.Key("interface-stream-reveal-"+opt.id)).
				Height(28).Padding(0, 11).Radius(8).
				AlignItems(ui.Center).Justify(ui.Center).
				Label(opt.label).AccessSelected(selected)
			bg := p.SurfaceSubtle
			border := p.Border
			fg := p.Text
			weight := kit.WeightRegular
			if selected {
				bg = p.Accent.Alpha(0.12)
				border = p.Accent.Alpha(0.55)
				fg = p.Accent
				weight = kit.WeightStrong
			} else if btn.Hovered() {
				bg = p.Hover
			}
			btn.Background(bg).Border(1, border).Children(func() {
				ui.Text(c, opt.label).FontSize(kit.FontBody).FontWeight(weight).TextColor(fg).SingleLine()
			})
			kit.ApplyTouchPressScale(c, btn, 0.96, disableMotion)
			btn.OnClick(func() {
				onSelect(opt.id)
			})
		}
	})
}

func (s *Controller) renderStreamRevealPreview(
	c *ui.Context, p kit.Palette, tx locales.Messages, opts streamRevealPreviewOpts,
) {
	curEffect, curUnit, motionInt, disableMotion, previewSt, onReplay :=
		opts.effect, opts.unit, opts.motion, opts.disableMotion, opts.state, opts.onReplay
	f := &s.host.Prefs().Interface
	dark := false
	if th := c.Theme(); th != nil {
		dark = th.Dark
	}
	scale := kit.StreamRevealMotionScale(kit.MotionMode(motionInt))
	primary, secondary, tertiary := kit.PixelAccents(dark, p)
	cfg := streamreveal.Config{
		Effect:          curEffect,
		Unit:            curUnit,
		MotionScale:     scale,
		DisableMotion:   disableMotion || curEffect == prefs.StreamRevealOff,
		Dark:            dark,
		AccentPrimary:   primary,
		AccentSecondary: secondary,
		AccentTertiary:  tertiary,
	}

	fullText := tx.StreamRevealPreviewText()
	previewSrc := fullText
	streaming := false
	if !cfg.DisableMotion && !previewSt.startAt.IsZero() {
		feedDur := time.Duration(float64(1350*time.Millisecond) / float64(max(scale, 1.0)))
		elapsed := c.Now().Sub(previewSt.startAt)
		if elapsed < 0 {
			elapsed = 0
		}
		if elapsed < feedDur {
			streaming = true
			progress := 0.08 + 0.92*(elapsed.Seconds()/feedDur.Seconds())
			previewSrc = streamreveal.PreviewStreamSource(fullText, progress, cfg)
		}
	}

	ui.Box(c).FillWidth().Padding(10, 12).Radius(10).Background(p.SurfaceSubtle).Border(1, p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c.Key(fmt.Sprintf("stream-reveal-preview-%s-%s-%d", curEffect, curUnit, previewSt.seq))).
				Grow(1).MinWidth(0).Children(func() {
				if disableMotion && curEffect != prefs.StreamRevealOff {
					ui.Text(c, tx.StreamRevealDisabledByMotion()).FontSize(kit.FontLabel).TextColor(p.Muted)
					return
				}
				uiFont := f.FontFamily
				if uiFont == "" && c.Theme() != nil {
					uiFont = c.Theme().Font
				}
				mdOpts := &markdown.Options{
					Theme: &markdown.Theme{
						Font:           uiFont,
						CodeFont:       f.MonoFontFamily,
						FontSize:       13,
						LineHeight:     1.5,
						Text:           p.Text,
						Strong:         p.Text,
						Code:           p.Text,
						CodeBackground: p.Text.Alpha(0.08),
						Link:           p.Accent,
					},
				}
				mdEl := streamreveal.RenderMarkdownWithConfig(c, previewSrc, mdOpts, streaming, cfg)
				if !cfg.DisableMotion && !previewSt.startAt.IsZero() && (streaming || !streamreveal.Revealed(mdEl)) {
					c.AnimationFrame()
				}
			})
			replayBtn := ui.ButtonBase(c.Key("interface-stream-reveal-replay")).
				Height(26).Padding(0, 10).Radius(7).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Center).
				Label(tx.StreamRevealReplay()).
				Disabled(disableMotion || curEffect == prefs.StreamRevealOff)
			bg := p.Pane
			if replayBtn.Hovered() && !disableMotion && curEffect != prefs.StreamRevealOff {
				bg = p.Hover
			}
			replayBtn.Background(bg).Border(1, p.Border).Children(func() {
				col := p.Text
				if disableMotion || curEffect == prefs.StreamRevealOff {
					col = p.Muted
				}
				ui.Text(c, tx.StreamRevealReplay()).FontSize(kit.FontLabel).TextColor(col).SingleLine()
			})
			kit.ApplyTouchPressScale(c, replayBtn, 0.96, disableMotion)
			replayBtn.OnClick(onReplay)
		})
	}).Margin(0, 0, 8, 0)
}

func streamRevealUnitToSegIndex(u string) int {
	switch prefs.NormalizeStreamRevealUnit(u) {
	case prefs.StreamRevealUnitLetter:
		return 1
	case prefs.StreamRevealUnitWord:
		return 2
	case prefs.StreamRevealUnitPhrase:
		return 3
	default:
		return 0
	}
}

func segIndexToStreamRevealUnit(idx int) string {
	switch idx {
	case 1:
		return prefs.StreamRevealUnitLetter
	case 2:
		return prefs.StreamRevealUnitWord
	case 3:
		return prefs.StreamRevealUnitPhrase
	default:
		return prefs.StreamRevealUnitAuto
	}
}
