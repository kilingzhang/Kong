package streamreveal

import (
	"strings"

	"github.com/egoist/mygo/ui"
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
	AccentPrimary   ui.Color
	AccentSecondary ui.Color
	AccentTertiary  ui.Color
}

type contextKey struct{}

type contextBox struct {
	cfg Config
}

// SetContext attaches the active streaming reveal configuration to the root UI context.
func SetContext(c *ui.Context, cfg Config) {
	if c == nil || !c.Root().Valid() {
		return
	}
	st := ui.Local(c.Root(), contextKey{}, func() contextBox { return contextBox{} })
	st.cfg = normalizeConfig(cfg, c)
}

// FromContext returns the streaming reveal configuration published on c's root.
func FromContext(c *ui.Context) Config {
	var cfg Config
	if c != nil && c.Root().Valid() {
		st := ui.Local(c.Root(), contextKey{}, func() contextBox { return contextBox{} })
		cfg = st.cfg
	}
	return normalizeConfig(cfg, c)
}

func normalizeConfig(cfg Config, c *ui.Context) Config {
	cfg.Effect = NormalizeEffect(cfg.Effect)
	cfg.Unit = NormalizeUnit(cfg.Unit)
	if cfg.MotionScale <= 0 {
		cfg.MotionScale = 1
	}
	if c != nil {
		th := c.Theme()
		if th != nil {
			cfg.Dark = th.Dark
			if cfg.AccentPrimary.A == 0 {
				cfg.AccentPrimary = th.Accent
			}
		}
		if c.Preferences().ReduceMotion || c.Instant() {
			cfg.DisableMotion = true
		}
	}
	if cfg.AccentPrimary.A == 0 {
		if cfg.Dark {
			cfg.AccentPrimary = ui.RGB(94, 156, 255)
		} else {
			cfg.AccentPrimary = ui.RGB(48, 108, 224)
		}
	}
	if cfg.AccentSecondary.A == 0 {
		if cfg.Dark {
			cfg.AccentSecondary = ui.RGB(184, 128, 255)
		} else {
			cfg.AccentSecondary = ui.RGB(142, 74, 212)
		}
	}
	if cfg.AccentTertiary.A == 0 {
		if cfg.Dark {
			cfg.AccentTertiary = ui.RGB(255, 132, 92)
		} else {
			cfg.AccentTertiary = ui.RGB(235, 104, 75)
		}
	}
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
	case EffectSoftEdge, "sweep", "soft-edge", "":
		return EffectSoftEdge
	default:
		return EffectSoftEdge
	}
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
	case UnitAuto, "":
		return UnitAuto
	default:
		return UnitAuto
	}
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
