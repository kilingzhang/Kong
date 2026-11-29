package main

import (
	"fmt"
	"math"
	"strings"

	"kong/internal/ui/kit"
	"kong/locales"
)

func uiFontIncludesCJKFallback(family string) bool {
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

func (a *app) uiFontFamily() string {
	raw := strings.TrimSpace(a.prefs.Interface.FontFamily)
	if raw == "" || strings.Contains(raw, ",") || uiFontIncludesCJKFallback(raw) {
		return raw
	}
	// Pair pure Latin single-family selections with PingFang SC so CoreText
	// cascades Chinese glyphs cleanly across weights instead of mixing metrics.
	return raw + ", PingFang SC"
}

func (a *app) monoFontFamily() string {
	m := strings.TrimSpace(a.prefs.Interface.MonoFontFamily)
	if m == "" {
		return agentCardMonoFont
	}
	if strings.Contains(strings.ToLower(m), "monospace") {
		return m
	}
	return m + ", " + agentCardMonoFont
}

func (a *app) contentFontSizeFloat() float64 {
	if a.prefs.Interface.FontSize <= 0 {
		return 14
	}
	return max(12, min(20, a.prefs.Interface.FontSize))
}

func (a *app) contentFontSize() float32 {
	return float32(a.contentFontSizeFloat())
}

func (a *app) contentFontDelta() float32 {
	return a.contentFontSize() - 14
}

func (a *app) proseLineHeight() float32 {
	if a.prefs.Interface.LineHeight <= 0 {
		return kit.DefaultProseLineHeight
	}
	return float32(max(1.2, min(2.0, a.prefs.Interface.LineHeight)))
}

func (a *app) resolvedUIZoom() float32 {
	if a.prefs.Interface.UIScale <= 0 {
		return 1
	}
	return float32(max(80.0, min(150.0, a.prefs.Interface.UIScale))) / 100
}

const (
	defaultContentMaxWidth = 840
	minContentMaxWidth     = 640
	maxContentMaxWidth     = 1400 // >= 1400 means Full width (unbounded within pane padding)
	stepContentMaxWidth    = 20
)

func (a *app) contentMaxWidthSetting() float64 {
	v := a.prefs.Interface.ContentMaxWidth
	if v <= 0 {
		switch strings.TrimSpace(a.prefs.Interface.ContentWidth) {
		case "Standard":
			v = 740
		case "Wide":
			v = 1040
		case "Full":
			v = maxContentMaxWidth
		default:
			v = defaultContentMaxWidth
		}
	}
	return max(minContentMaxWidth, min(maxContentMaxWidth, math.Round(v/stepContentMaxWidth)*stepContentMaxWidth))
}

func (a *app) contentWidthDisplay(tx locales.Messages) string {
	w := a.contentMaxWidthSetting()
	if w >= maxContentMaxWidth {
		return tx.ContentWidthFull()
	}
	return fmt.Sprintf("%.0f", w)
}

func (a *app) stepContentWidth(delta float64) {
	a.prefs.Interface.ContentMaxWidth = max(minContentMaxWidth, min(maxContentMaxWidth, a.contentMaxWidthSetting()+delta))
	a.prefs.Interface.ContentWidth = ""
	a.preferencesChanged()
}

func (a *app) agentChatColumnMaxWidth(_ float32) float32 {
	w := a.contentMaxWidthSetting()
	if w >= maxContentMaxWidth {
		return 4096
	}
	return float32(w)
}

func (a *app) agentNewSessionMaxWidth(paneW float32) float32 {
	w := a.contentMaxWidthSetting()
	if w >= maxContentMaxWidth {
		if paneW > 0 {
			return min(1200, max(860, paneW*0.82))
		}
		return 960
	}
	return max(640, min(1120, float32(math.Round(w*0.90))))
}

func (a *app) agentUserBubbleMaxWidth(paneW float32) float32 {
	colW := a.agentChatColumnMaxWidth(paneW)
	if colW >= 4000 {
		if paneW > 0 {
			colW = max(840, paneW-36)
		} else {
			colW = 1180
		}
	}
	return max(480, min(620, colW*0.72))
}

func (a *app) filePreviewMarkdownMaxWidth(paneW float32) float32 {
	return max(740, a.agentChatColumnMaxWidth(paneW))
}

func (a *app) scaledDocFont(base float32) float32 {
	d := a.contentFontDelta()
	if d == 0 {
		return base
	}
	return max(9.5, base+d*0.85)
}

func (a *app) scaledCardMonoFont(base float32) float32 {
	d := a.contentFontDelta()
	if d == 0 {
		return base
	}
	return max(9.5, base+d*0.80)
}

func (a *app) hasCustomTypography() bool {
	f := a.prefs.Interface
	return strings.TrimSpace(f.FontFamily) != "" ||
		strings.TrimSpace(f.MonoFontFamily) != "" ||
		a.contentFontSize() != 14 ||
		math.Abs(float64(a.proseLineHeight()-kit.DefaultProseLineHeight)) >= 0.005 ||
		math.Abs(float64(a.resolvedUIZoom()-1)) >= 0.005 ||
		a.contentMaxWidthSetting() != defaultContentMaxWidth ||
		f.SidebarText > 13
}

func (a *app) resetTypography() {
	f := &a.prefs.Interface
	f.FontFamily = ""
	f.MonoFontFamily = ""
	f.FontSize = 14
	f.LineHeight = kit.DefaultProseLineHeight
	f.UIScale = 100
	f.ContentMaxWidth = defaultContentMaxWidth
	f.ContentWidth = ""
	f.SidebarText = 13
	a.preferencesChanged()
}
