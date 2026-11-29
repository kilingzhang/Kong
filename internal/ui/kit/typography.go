package kit

import (
	"fmt"
	"math"
	"strings"

	"kong/locales"
)

const (
	DefaultContentMaxWidth = 840
	MinContentMaxWidth     = 640
	MaxContentMaxWidth     = 1400 // >= 1400 means Full width (unbounded within pane padding)
	StepContentMaxWidth    = 20
)

func fontIncludesCJKFallback(family string) bool {
	lower := strings.ToLower(family)
	for _, sub := range []string{"pingfang", "hiragino", "songti", "heiti", "kaiti", "yuanti", "cjk", "system-ui", "sans-serif"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	for _, tok := range strings.FieldsFunc(lower, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_'
	}) {
		switch tok {
		case "sc", "tc", "jp", "kr":
			return true
		}
	}
	return false
}

// UIFontFamily resolves the UI font stack with PingFang SC cascade fallback when needed.
func UIFontFamily(fontFamily string) string {
	raw := strings.TrimSpace(fontFamily)
	if raw == "" || strings.Contains(raw, ",") || fontIncludesCJKFallback(raw) {
		return raw
	}
	// Pair pure Latin single-family selections with PingFang SC so CoreText
	// cascades Chinese glyphs cleanly across weights instead of mixing metrics.
	return raw + ", PingFang SC"
}

// MonoFontFamily resolves the monospace font stack falling back to fallbackStack.
func MonoFontFamily(monoFontFamily, fallbackStack string) string {
	m := strings.TrimSpace(monoFontFamily)
	if m == "" {
		return fallbackStack
	}
	if strings.Contains(strings.ToLower(m), "monospace") {
		return m
	}
	return m + ", " + fallbackStack
}

// ContentFontSizeFloat clamps content font size to [12, 20], defaulting to 14.
func ContentFontSizeFloat(fontSize float64) float64 {
	if fontSize <= 0 {
		return 14
	}
	return max(12, min(20, fontSize))
}

// ProseLineHeight clamps prose line height to [1.2, 2.0], defaulting to DefaultProseLineHeight.
func ProseLineHeight(lineHeight float64) float32 {
	if lineHeight <= 0 {
		return DefaultProseLineHeight
	}
	return float32(max(1.2, min(2.0, lineHeight)))
}

// ResolvedUIZoom returns the normalized UI scale multiplier in [0.8, 1.5].
func ResolvedUIZoom(uiScale float64) float32 {
	if uiScale <= 0 {
		return 1
	}
	return float32(max(80.0, min(150.0, uiScale))) / 100
}

// ContentMaxWidthSetting resolves numeric or preset content width aligned to stepContentMaxWidth.
func ContentMaxWidthSetting(maxW float64, widthPreset string) float64 {
	v := maxW
	if v <= 0 {
		switch strings.TrimSpace(widthPreset) {
		case "Standard":
			v = 740
		case "Wide":
			v = 1040
		case "Full":
			v = MaxContentMaxWidth
		default:
			v = DefaultContentMaxWidth
		}
	}
	return max(MinContentMaxWidth, min(MaxContentMaxWidth, math.Round(v/StepContentMaxWidth)*StepContentMaxWidth))
}

// ContentWidthDisplay formats content width for settings controls.
func ContentWidthDisplay(tx locales.Messages, maxW float64, widthPreset string) string {
	w := ContentMaxWidthSetting(maxW, widthPreset)
	if w >= MaxContentMaxWidth {
		return tx.ContentWidthFull()
	}
	return fmt.Sprintf("%.0f", w)
}

// AgentChatColumnMaxWidth returns the reading column max width inside a chat pane.
func AgentChatColumnMaxWidth(maxW float64, widthPreset string) float32 {
	w := ContentMaxWidthSetting(maxW, widthPreset)
	if w >= MaxContentMaxWidth {
		return 4096
	}
	return float32(w)
}

// AgentNewSessionMaxWidth returns the centered empty-session card max width.
func AgentNewSessionMaxWidth(maxW float64, widthPreset string, paneW float32) float32 {
	w := ContentMaxWidthSetting(maxW, widthPreset)
	if w >= MaxContentMaxWidth {
		if paneW > 0 {
			return min(1200, max(860, paneW*0.82))
		}
		return 960
	}
	return max(640, min(1120, float32(math.Round(w*0.90))))
}

// AgentUserBubbleMaxWidth returns the max width for user message bubbles in a chat pane.
func AgentUserBubbleMaxWidth(maxW float64, widthPreset string, paneW float32) float32 {
	colW := AgentChatColumnMaxWidth(maxW, widthPreset)
	if colW >= 4000 {
		if paneW > 0 {
			colW = max(840, paneW-36)
		} else {
			colW = 1180
		}
	}
	return max(480, min(620, colW*0.72))
}

// ScaledDocFont scales a document font size proportionally to ContentFontSizeFloat.
func ScaledDocFont(fontSize float64, base float32) float32 {
	d := float32(ContentFontSizeFloat(fontSize)) - 14
	if d == 0 {
		return base
	}
	return max(9.5, base+d*0.85)
}

// ScaledCardMonoFont scales a monospace card font size proportionally to ContentFontSizeFloat.
func ScaledCardMonoFont(fontSize float64, base float32) float32 {
	d := float32(ContentFontSizeFloat(fontSize)) - 14
	if d == 0 {
		return base
	}
	return max(9.5, base+d*0.80)
}
