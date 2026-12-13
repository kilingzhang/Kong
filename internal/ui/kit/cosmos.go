package kit

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/cosmos"
)

// NewSessionCosmosOpts configures drawing the empty-chat pixel cosmos backdrop.
type NewSessionCosmosOpts struct {
	Dark           bool
	Palette        Palette
	SeedOverride   uint64
	Mode           MotionMode
	MotionDisabled bool
	Mobile         bool
	// Paused freezes the live sky while the window is not the active one.
	Paused bool
}

// AquariumDrawOpts configures drawing the screensaver aquarium overlay.
type AquariumDrawOpts struct {
	Cell          float32
	Dark          bool
	Palette       Palette
	Now           time.Time
	DisableMotion bool
}

// CosmosPaletteFor maps Kong theme tokens onto a cosmos.Palette.
func CosmosPaletteFor(dark bool, p Palette) cosmos.Palette {
	def := Colors(dark)
	primary, secondary, tertiary := PixelAccents(dark, p)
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

// DrawNewSessionCosmos draws the animated pixel cosmos backdrop for a blank chat pane.
func DrawNewSessionCosmos(pt *ui.Painter, box ui.Rect, state *cosmos.DirectorState, o NewSessionCosmosOpts) {
	speed := 1.08
	switch o.Mode {
	case MotionNatural:
		speed = 0.92
	case MotionOverdrive:
		speed = 1.24
	}
	cosmos.Draw(pt, box, CosmosPaletteFor(o.Dark, o.Palette), state, cosmos.DrawOpts{
		SeedOverride:   o.SeedOverride,
		Speed:          speed,
		MotionDisabled: o.MotionDisabled,
		Mobile:         o.Mobile,
		Paused:         o.Paused,
	})
}

// DrawAquarium renders the screensaver pixel aquarium over box using palette-derived accents.
func DrawAquarium(aq *cosmos.Aquarium, pt *ui.Painter, box ui.Rect, o AquariumDrawOpts) {
	if aq == nil {
		return
	}
	primary, secondary, tertiary := PixelAccents(o.Dark, o.Palette)
	warn := o.Palette.Warning
	if warn.A == 0 {
		warn = Colors(o.Dark).Warning
	}
	aq.Draw(pt, box, o.Cell, o.Dark, cosmos.AquariumPalette{
		Primary:   primary,
		Secondary: secondary,
		Tertiary:  tertiary,
		Warning:   warn,
		Text:      o.Palette.Text,
		Canvas:    o.Palette.Canvas,
	}, o.Now, o.DisableMotion)
}
