package kit

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/cosmos"
)

// NewSessionCosmosOpts configures the pixel cosmos behind an empty chat.
type NewSessionCosmosOpts struct {
	SeedOverride   uint64
	MotionDisabled bool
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

// NewSessionCosmos draws the animated pixel cosmos behind what pane holds.
func NewSessionCosmos(pane ui.Element, p Palette, state *cosmos.DirectorState, now func() NewSessionCosmosOpts) {
	speed := 1.08
	switch MotionContextMode() {
	case MotionNatural:
		speed = 0.92
	case MotionOverdrive:
		speed = 1.24
	}
	still, mobile := look().Still, !PlatformDesktop
	cosmos.Show(pane, CosmosPaletteFor(IsDark(), p), state, func() cosmos.DrawOpts {
		o := now()
		return cosmos.DrawOpts{SeedOverride: o.SeedOverride, Speed: speed, MotionDisabled: still || o.MotionDisabled, Mobile: mobile, Paused: o.Paused}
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
