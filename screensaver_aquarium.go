package main

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/cosmos"
	"kong/internal/ui/kit"
)

var screensaverFishSpeciesTable = cosmos.AquariumFishSpeciesTable

type screensaverAquarium struct {
	cosmos.Aquarium
}

func (aq *screensaverAquarium) ensureInit(seed uint64, now time.Time, w, h float32) {
	aq.Aquarium.EnsureInit(seed, now, w, h)
}

func (aq *screensaverAquarium) pause(now time.Time)  { aq.Aquarium.Pause(now) }
func (aq *screensaverAquarium) freeze(now time.Time) { aq.Aquarium.Freeze(now) }
func (aq *screensaverAquarium) feed(now time.Time, x, y float32) {
	aq.Aquarium.Feed(now, x, y)
}

func (aq *screensaverAquarium) advance(now time.Time, dt float64, w, h float32, st *onboardingFluidState) {
	var emit func(time.Time, float32, float32, float32, float32, float64)
	if st != nil {
		emit = st.emitWave
	}
	aq.Aquarium.Advance(now, dt, w, h, emit)
}

func (aq *screensaverAquarium) draw(pt *ui.Painter, box ui.Rect, cell float32, dark bool, p kit.Palette, now time.Time, disableMotion bool) {
	primary, secondary, tertiary := kit.PixelAccents(dark, p)
	warn := p.Warning
	if warn.A == 0 {
		warn = kit.Colors(dark).Warning
	}
	aq.Aquarium.Draw(pt, box, cell, dark, cosmos.AquariumPalette{
		Primary:   primary,
		Secondary: secondary,
		Tertiary:  tertiary,
		Warning:   warn,
		Text:      p.Text,
		Canvas:    p.Canvas,
	}, now, disableMotion)
}
