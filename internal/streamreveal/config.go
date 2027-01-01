package streamreveal

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// Effect identifiers for streaming text reveal animations.
const (
	EffectSoftEdge   = "soft_edge"
	EffectBlurIn     = "blur"
	EffectDecode     = "decode"
	EffectPixelTrail = "pixel_trail"
	EffectRise       = "rise"
	EffectOff        = "off"
)

// Chunk granularity options for grouping revealed tokens.
const (
	UnitAuto   = "auto"
	UnitLetter = "letter"
	UnitWord   = "word"
	UnitPhrase = "phrase"
)

// Config controls how streaming Markdown text reveals into view.
type Config struct {
	Effect          string
	Unit            string
	MotionScale     float32
	DisableMotion   bool
	Dark            bool
	AccentPrimary   s.Color
	AccentSecondary s.Color
	AccentTertiary  s.Color
}

// chosen tells the configuration of the app's settings.
var chosen = func() Config { return Config{} }

// Use has every text that is given no configuration of its own come in as cfg
// says.
func Use(cfg func() Config) { chosen = live.Of(cfg) }

// normalizeConfig fills in what cfg leaves out, in the window it shows in.
func normalizeConfig(c *ui.Context, cfg Config) Config {
	cfg.Effect = NormalizeEffect(cfg.Effect)
	cfg.Unit = NormalizeUnit(cfg.Unit)
	if cfg.MotionScale <= 0 {
		cfg.MotionScale = 1
	}
	th := c.Theme()
	cfg.Dark = th.Dark
	if c.Preferences().ReduceMotion || c.Instant() {
		cfg.DisableMotion = true
	}
	pick := func(col *s.Color, dark, light s.Color) {
		switch {
		case col.IsSet():
			*col = th.Resolve(*col)
		case cfg.Dark:
			*col = dark
		default:
			*col = light
		}
	}
	if !cfg.AccentPrimary.IsSet() {
		cfg.AccentPrimary = s.Palette.Accent
	}
	pick(&cfg.AccentPrimary, s.Color{}, s.Color{})
	pick(&cfg.AccentSecondary, s.RGB(184, 128, 255), s.RGB(142, 74, 212))
	pick(&cfg.AccentTertiary, s.RGB(255, 132, 92), s.RGB(235, 104, 75))
	return cfg
}

// NormalizeEffect canonicalizes an effect string to one of the supported Effect* values.
func NormalizeEffect(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case EffectBlurIn, "blur_in", "blur-in":
		return EffectBlurIn
	case EffectDecode:
		return EffectDecode
	case EffectPixelTrail, "pixel", "pixel-trail":
		return EffectPixelTrail
	case EffectRise:
		return EffectRise
	case EffectOff, "none":
		return EffectOff
	}
	return EffectSoftEdge
}

// NormalizeUnit canonicalizes a unit string to one of the supported Unit* values.
func NormalizeUnit(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case UnitLetter, "char":
		return UnitLetter
	case UnitWord:
		return UnitWord
	case UnitPhrase:
		return UnitPhrase
	}
	return UnitAuto
}

// EffectiveUnit resolves UnitAuto into the effect's curated default unit.
func EffectiveUnit(effect, unit string) string {
	u := NormalizeUnit(unit)
	if u != UnitAuto {
		return u
	}
	if NormalizeEffect(effect) == EffectRise {
		return UnitPhrase
	}
	return UnitLetter
}

func (c Config) enabled() bool {
	return !c.DisableMotion && c.Effect != EffectOff
}
