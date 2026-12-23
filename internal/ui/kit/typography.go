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

// Kong's text has three roles, and the person can pick a font for each: the text
// of the app, code, and the terminal, which has code's until it gets its own.
// These functions are the one place that says what a choice means. "" is the
// system's own font, and what a font lacks, or a font this device lacks, comes
// from the system's too: a choice synced from another device never turns into a
// lookalike.
const (
	// SystemCodeFont is the system's own font for code: SF Mono on Apple
	// devices, which has it under no name, and Cascadia Mono on Windows.
	SystemCodeFont = "monospace"
	systemTextFont = "system-ui"
)

// TextFont is the font of the app's text for the person's choice.
func TextFont(choice string) string {
	if choice = strings.TrimSpace(choice); choice == "" {
		return ""
	}
	return choice + ", " + systemTextFont
}

// CodeFont is the font of code for the person's choice.
func CodeFont(choice string) string {
	if choice = strings.TrimSpace(choice); choice == "" || choice == SystemCodeFont {
		return SystemCodeFont
	}
	return choice + ", " + SystemCodeFont
}

// TerminalFont is the terminal's font for the person's choices for it and for
// code.
func TerminalFont(choice, code string) string {
	if strings.TrimSpace(choice) == "" {
		choice = code
	}
	return CodeFont(choice)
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

// ContentMaxWidthSetting resolves numeric content width aligned to StepContentMaxWidth.
func ContentMaxWidthSetting(maxW float64) float64 {
	v := maxW
	if v <= 0 {
		v = DefaultContentMaxWidth
	}
	return max(MinContentMaxWidth, min(MaxContentMaxWidth, math.Round(v/StepContentMaxWidth)*StepContentMaxWidth))
}

// ContentWidthDisplay formats content width for settings controls.
func ContentWidthDisplay(tx locales.Messages, maxW float64) string {
	w := ContentMaxWidthSetting(maxW)
	if w >= MaxContentMaxWidth {
		return tx.ContentWidthFull()
	}
	return fmt.Sprintf("%.0f", w)
}

// AgentChatColumnMaxWidth returns the reading column max width inside a chat pane.
func AgentChatColumnMaxWidth(maxW float64) float32 {
	w := ContentMaxWidthSetting(maxW)
	if w >= MaxContentMaxWidth {
		return 4096
	}
	return float32(w)
}

// AgentNewSessionMaxWidth returns the centered empty-session card max width.
func AgentNewSessionMaxWidth(maxW float64, paneW float32) float32 {
	w := ContentMaxWidthSetting(maxW)
	if w >= MaxContentMaxWidth {
		if paneW > 0 {
			return min(1200, max(860, paneW*0.82))
		}
		return 960
	}
	return max(640, min(1120, float32(math.Round(w*0.90))))
}

// AgentUserBubbleMaxWidth returns the max width for user message bubbles in a chat pane.
func AgentUserBubbleMaxWidth(maxW float64, paneW float32) float32 {
	colW := AgentChatColumnMaxWidth(maxW)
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
