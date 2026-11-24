package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/cosmos"
)

type (
	cosmosPhenomenonKind = cosmos.PhenomenonKind
	cosmosPRNG           = cosmos.PRNG
	cosmosDirectorState  = cosmos.DirectorState
)

const (
	cosmosKindKongOrbiter     = cosmos.KindKongOrbiter
	cosmosKindArcComet        = cosmos.KindArcComet
	cosmosKindPulsarRipple    = cosmos.KindPulsarRipple
	cosmosKindShepherdCluster = cosmos.KindShepherdCluster
	cosmosKindBinarySpiral    = cosmos.KindBinarySpiral
	cosmosKindMeteorTrio      = cosmos.KindMeteorTrio
	cosmosKindStarfury        = cosmos.KindStarfury
)

func newCosmosSeed(override uint64) uint64     { return cosmos.NewSeed(override) }
func clampCosmos(v, lo, hi float32) float32    { return cosmos.Clamp(v, lo, hi) }
func newCosmosPRNG(seed uint64) cosmosPRNG     { return cosmos.NewPRNG(seed) }

func cosmosPaletteFor(dark bool, p uiPalette) cosmos.Palette {
	def := uiColors(dark)
	primary, secondary, tertiary := pixelAccents(dark, p)
	warn := p.Warning
	if warn.A == 0 {
		warn = def.Warning
	}
	info := p.Info
	if info.A == 0 {
		info = def.Info
	}
	canvas := p.Canvas
	if canvas.A == 0 {
		canvas = def.Canvas
	}
	text := p.Text
	if text.A == 0 {
		text = def.Text
	}
	return cosmos.Palette{
		Primary:   primary,
		Secondary: secondary,
		Tertiary:  tertiary,
		Warning:   warn,
		Info:      info,
		Canvas:    canvas,
		Text:      text,
		Border:    p.Border,
		Dark:      dark,
	}
}

func (a *app) drawAgentNewSessionCosmos(pt *ui.Painter, box ui.Rect, dark bool, p uiPalette, pv *agentPaneView, motionDisabled bool) {
	speed := 1.08
	switch motionMode(a.motion) {
	case motionNatural:
		speed = 0.92
	case motionOverdrive:
		speed = 1.24
	}
	cosmos.Draw(pt, box, cosmosPaletteFor(dark, p), &pv.cosmos, a.agent.cosmosSeedOverride, speed, motionDisabled)
}

func snapCosmosGridCenter(x, y, cell float32) (float32, float32) {
	return cosmos.SnapGridCenter(x, y, cell)
}
