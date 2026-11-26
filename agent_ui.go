package main

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentsvc"
	"kong/internal/usagesvc"
	"kong/internal/workbench"
	"kong/locales"
)

type agentTones struct {
	Secondary    ui.Color
	Tertiary     ui.Color
	Rail         ui.Color
	CardBg       ui.Color
	CardBorder   ui.Color
	UserBubbleBg ui.Color
}

type agentSidebarTones struct {
	TitleActive ui.Color
	TitleFailed ui.Color
	TitleRecede ui.Color
	Section     ui.Color
	Meta        ui.Color
}

func (a *app) agentSidebarTextTones(t *ui.Theme, p uiPalette) agentSidebarTones {
	sectionAlpha := float32(0.50)
	recedeAlpha := float32(0.66)
	metaAlpha := float32(0.48)
	if t.Dark {
		sectionAlpha = 0.54
		recedeAlpha = 0.73
		metaAlpha = 0.50
	}
	return agentSidebarTones{
		TitleActive: p.Text,
		TitleFailed: p.Text.Alpha(0.95),
		TitleRecede: p.Text.Alpha(recedeAlpha),
		Section:     p.Text.Alpha(sectionAlpha),
		Meta:        p.Text.Alpha(metaAlpha),
	}
}

func (a *app) agentChatTones(t *ui.Theme, p uiPalette) agentTones {
	if a.material == 0 {
		if t.Dark {
			canvasWell := p.Canvas
			if canvasWell == (ui.Color{}) {
				canvasWell = ui.Hex("#10131e")
			}
			return agentTones{
				Secondary:    p.Text.Alpha(0.72),
				Tertiary:     p.Text.Alpha(0.46),
				Rail:         p.Text.Alpha(0.14),
				CardBg:       canvasWell.Alpha(0.28),
				CardBorder:   t.Text.Alpha(0.085),
				UserBubbleBg: t.Text.Alpha(0.08),
			}
		}
		return agentTones{
			Secondary:    p.Text.Alpha(0.66),
			Tertiary:     p.Text.Alpha(0.44),
			Rail:         p.Text.Alpha(0.13),
			CardBg:       ui.RGBA(0, 0, 0, 0.034),
			CardBorder:   p.Text.Alpha(0.08),
			UserBubbleBg: p.Text.Alpha(0.048),
		}
	}
	surf := a.agentSurfaces(t, p)
	if t.Dark {
		return agentTones{
			Secondary:    p.Text.Mix(p.Muted, 0.55),
			Tertiary:     p.Muted.Alpha(0.78),
			Rail:         p.BorderStrong,
			CardBg:       p.SurfaceSubtle,
			CardBorder:   p.Border,
			UserBubbleBg: surf.UserBubbleBg,
		}
	}
	return agentTones{
		Secondary:    p.Muted,
		Tertiary:     p.Tertiary,
		Rail:         p.BorderStrong,
		CardBg:       p.SurfaceSubtle,
		CardBorder:   p.Border,
		UserBubbleBg: surf.UserBubbleBg,
	}
}

var (
	agentChevronRight = iconRef{
		symbol: "chevron.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 3.8L10.2 8 6 12.2"/>` +
				`</svg>`,
		)),
	}
	agentTraceChevronRight = iconRef{
		symbol: "chevron.right",
		weight: sfsymbols.Light,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.2 4.3L9.9 8l-3.7 3.7"/>` +
				`</svg>`,
		)),
	}
	agentFolderIcon = iconRef{
		symbol: "folder",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 4.25A1.5 1.5 0 0 1 3.25 2.75h2.72a1.25 1.25 0 0 1 .95.44l.83.97a.75.75 0 0 0 .57.26h4.43a1.5 1.5 0 0 1 1.5 1.5v6.08a1.5 1.5 0 0 1-1.5 1.5H3.25a1.5 1.5 0 0 1-1.5-1.5V4.25z"/>` +
				`</svg>`,
		)),
	}
	agentSendIcon = iconRef{
		symbol: "arrow.up",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 12.5V3.5M4.2 7.2L8 3.4l3.8 3.8"/>` +
				`</svg>`,
		)),
	}
	agentQueueIcon = iconRef{
		symbol: "list.number",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.2 4.2h7M6.2 8h7M6.2 11.8h7"/>` +
				`<circle cx="3.2" cy="4.2" r="0.7" fill="currentColor" stroke="none"/>` +
				`<circle cx="3.2" cy="8" r="0.7" fill="currentColor" stroke="none"/>` +
				`<circle cx="3.2" cy="11.8" r="0.7" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	agentSteerIcon = iconRef{
		symbol: "arrow.turn.left.up",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.5 12H8.5a2 2 0 0 1-2-2V3.8"/>` +
				`<path d="M3.5 6.8L6.5 3.8l3 3"/>` +
				`</svg>`,
		)),
	}
	agentStopIcon = iconRef{
		symbol: "stop.fill",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="3.25" y="3.25" width="9.5" height="9.5" rx="2"/>` +
				`</svg>`,
		)),
	}
	agentBranchIcon = iconRef{
		symbol: "arrow.triangle.branch",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="5" cy="3.8" r="1.6"/>` +
				`<circle cx="5" cy="12.2" r="1.6"/>` +
				`<circle cx="11.2" cy="5.5" r="1.6"/>` +
				`<path d="M5 5.4v5.2M11.2 7.1c0 2.4-6.2 1.6-6.2 3.5"/>` +
				`</svg>`,
		)),
	}
	agentShieldWriteIcon = iconRef{
		symbol: "checkmark.shield",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<path d="M5.6 8.1l1.7 1.7 3.2-3.4"/>` +
				`</svg>`,
		)),
	}
	agentShieldReadIcon = iconRef{
		symbol: "lock.shield",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<rect x="5.9" y="7.2" width="4.2" height="3.1" rx="0.8"/>` +
				`<path d="M6.8 7.2V6.1a1.2 1.2 0 0 1 2.4 0v1.1"/>` +
				`</svg>`,
		)),
	}
	agentShieldFullIcon = iconRef{
		symbol: "exclamationmark.shield",
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<path d="M8 5.1v3.2"/>` +
				`<circle cx="8" cy="10.8" r="0.65" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	agentSearchIcon = iconRef{
		symbol: "magnifyingglass",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="7" cy="7" r="4.3"/>` +
				`<path d="M10.3 10.3L13.6 13.6"/>` +
				`</svg>`,
		)),
	}
	agentListFilterIcon = iconRef{
		symbol: "line.3.horizontal.decrease",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M4.5 8h7M6.5 11.8h3"/>` +
				`</svg>`,
		)),
	}
	agentFolderPlusIcon = iconRef{
		symbol: "folder.badge.plus",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 4.25A1.5 1.5 0 0 1 3.25 2.75h2.72a1.25 1.25 0 0 1 .95.44l.83.97a.75.75 0 0 0 .57.26h4.43a1.5 1.5 0 0 1 1.5 1.5v1.4"/>` +
				`<path d="M1.75 5.2v6.65a1.5 1.5 0 0 0 1.5 1.5h5.1"/>` +
				`<path d="M11.75 9.2v4.6M9.45 11.5h4.6"/>` +
				`</svg>`,
		)),
	}
	agentSquarePenIcon = iconRef{
		symbol: "square.and.pencil",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.4 2.75H4a1.5 1.5 0 0 0-1.5 1.5v7.75a1.5 1.5 0 0 0 1.5 1.5h7.75a1.5 1.5 0 0 0 1.5-1.5V6.6"/>` +
				`<path d="M12.8 2.2a1.2 1.2 0 0 1 1.7 1.7L8.1 10.3l-2.3.6.6-2.3 6.4-6.4z"/>` +
				`</svg>`,
		)),
	}
	agentPinIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 2.75h4.5l-.6 3.55 1.85 1.85v1.1H4.5v-1.1l1.85-1.85-.6-3.55z"/>` +
				`<path d="M8 9.25v4"/>` +
				`</svg>`,
		)),
	}
	agentPinFillIcon = iconRef{
		symbol: "pin.fill",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor" stroke="currentColor" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 2.4h4l-.65 3.6 2 2v1H4.65v-1l2-2L6 2.4z"/>` +
				`<path d="M8 9v4.6" fill="none" stroke-width="1.4"/>` +
				`</svg>`,
		)),
	}
	agentPinSlashIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 2.75h4.5l-.6 3.55 1.6 1.6"/>` +
				`<path d="M4.5 9.25h4.6M8 9.25v4M2.75 2.75l10.5 10.5"/>` +
				`</svg>`,
		)),
	}
	agentCheckIcon = iconRef{
		symbol: "checkmark",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.4 8.3l3 3.1 6.2-6.6"/>` +
				`</svg>`,
		)),
	}
	agentSunIcon = iconRef{
		symbol: "sun.max",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="3"/>` +
				`<path d="M8 1.8v1.4M8 12.8v1.4M1.8 8h1.4M12.8 8h1.4M3.6 3.6l1 1M11.4 11.4l1 1M12.4 3.6l-1 1M4.6 11.4l-1 1"/>` +
				`</svg>`,
		)),
	}
	agentMoonIcon = iconRef{
		symbol: "moon",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.9 10.2A5.2 5.2 0 0 1 5.8 3.1a5.4 5.4 0 1 0 7.1 7.1z"/>` +
				`</svg>`,
		)),
	}
	agentSettleCheckIcon = iconRef{
		symbol: "checkmark.circle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.6"/>` +
				`<path d="M5.6 8.2l1.6 1.7 3.3-3.5"/>` +
				`</svg>`,
		)),
	}
	agentOlderClockIcon = iconRef{
		symbol: "clock",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.6"/>` +
				`<path d="M8 4.8v3.3l2.2 1.4"/>` +
				`</svg>`,
		)),
	}
	navBackIcon = iconRef{
		symbol: "arrow.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.75 8H3.4M7.2 4.1L3.3 8l3.9 3.9"/>` +
				`</svg>`,
		)),
	}
	navForwardIcon = iconRef{
		symbol: "arrow.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.25 8h9.35M8.8 4.1L12.7 8l-3.9 3.9"/>` +
				`</svg>`,
		)),
	}
	agentSparkIcon = iconRef{
		symbol: "sparkle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M8 1.8v12.4M1.8 8h12.4M3.6 3.6l8.8 8.8M12.4 3.6l-8.8 8.8"/>` +
				`</svg>`,
		)),
	}
	agentPaperclipIcon = iconRef{
		symbol: "paperclip",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M11.6 5.2L6.3 10.5a2 2 0 1 1-2.8-2.8l5.8-5.8a3.2 3.2 0 0 1 4.5 4.5l-5.8 5.8a4.4 4.4 0 0 1-6.2-6.2l5-5"/>` +
				`</svg>`,
		)),
	}
	agentMicIcon = iconRef{
		symbol: "mic",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="5.75" y="1.75" width="4.5" height="7.5" rx="2.25"/>` +
				`<path d="M3.25 7.5a4.75 4.75 0 0 0 9.5 0M8 12.25v2.25M5.5 14.5h5"/>` +
				`</svg>`,
		)),
	}
	agentPlayIcon = iconRef{
		symbol: "play.fill",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M4.2 3.1a.9.9 0 0 1 1.36-.77l7.5 4.65a.9.9 0 0 1 0 1.54l-7.5 4.65A.9.9 0 0 1 4.2 12.4V3.1z"/>` +
				`</svg>`,
		)),
	}
	agentPauseIcon = iconRef{
		symbol: "pause.fill",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="3.5" y="2.5" width="3" height="11" rx="1"/>` +
				`<rect x="9.5" y="2.5" width="3" height="11" rx="1"/>` +
				`</svg>`,
		)),
	}
	agentAudioWaveIcon = iconRef{
		symbol: "waveform",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M2.25 6.5v3M5 4.25v7.5M8 2.25v11.5M11 4.25v7.5M13.75 6.5v3"/>` +
				`</svg>`,
		)),
	}
	agentVisionIcon = iconRef{
		symbol: "photo",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="2"/>` +
				`<circle cx="5.5" cy="6" r="1"/>` +
				`<path d="M2.5 11.5l3.3-3.1a.8.8 0 0 1 1.1 0L9.2 10.7l1.5-1.4a.8.8 0 0 1 1.1 0L13.5 11"/>` +
				`</svg>`,
		)),
	}

	agentBoltIcon = iconRef{
		symbol: "bolt.fill",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M9.1 1.6L3.4 9.1h4.1l-.7 5.3 5.8-7.5H8.5l.6-5.3z"/>` +
				`</svg>`,
		)),
	}
	agentBoltOutlineIcon = iconRef{
		symbol: "bolt",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M9.1 1.9L3.7 9h3.9l-.6 5.1L12.3 7H8.4l.7-5.1z"/>` +
				`</svg>`,
		)),
	}
	agentResetIcon = iconRef{
		symbol: "arrow.counterclockwise",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.1 6.5A5.2 5.2 0 1 1 3.7 11"/>` +
				`<path d="M2.6 3.5v3.2h3.2"/>` +
				`</svg>`,
		)),
	}
	agentStarOutlineIcon = iconRef{
		symbol: "star",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M8 1.9l1.85 3.76 4.15.6-3 2.93.7 4.13L8 11.38l-3.7 1.94.7-4.13-3-2.93 4.15-.6L8 1.9z"/>` +
				`</svg>`,
		)),
	}
	agentStarFilledIcon = iconRef{
		symbol: "star.fill",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M8 1.7l1.95 3.95 4.35.63-3.15 3.07.74 4.34L8 11.64l-3.89 2.05.74-4.34L1.7 6.28l4.35-.63L8 1.7z"/>` +
				`</svg>`,
		)),
	}
	agentPromptTraceIcon = iconRef{
		symbol: "list.bullet.indent",
		weight: sfsymbols.Regular,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M2.5 8h.01M5 8h8.5M2.5 11.8h.01M5 11.8h6.5"/>` +
				`</svg>`,
		)),
	}
)

func (a *app) agentMotionDisabled(c *ui.Context) bool {
	if a != nil && a.motion == int(motionOff) {
		return true
	}
	return c != nil && (c.Preferences().ReduceMotion || c.Instant())
}

func (a *app) agentDisclosureAnim() ui.Animation {
	return motionDisclosureAnimForMode(motionMode(a.motion))
}

func (a *app) agentScrollGlideAnim() ui.Animation {
	return motionScrollGlideAnimForMode(motionMode(a.motion))
}

func (a *app) agentProgress(el ui.Element, key string, open bool, c *ui.Context) float32 {
	if a.agentMotionDisabled(c) {
		return el.Jump(key, boolToFloat(open))
	}
	return el.AnimateTo(key, boolToFloat(open), a.agentDisclosureAnim())
}

func (a *app) renderAgentSidebarBody(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, wl *workspaceLayout, topPadding float32) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	sideTones := a.agentSidebarTextTones(t, p)
	activeSessionID := a.activeSidebarSessionID(wl)

	a.agent.hoveredSessionID = ""
	a.agent.hoveredProjectID = ""

	phoneRoot := a.usesPhoneSessionRoot()
	bodyPadH := float32(8)
	bodyGap := float32(2)
	listGap := float32(1)
	if phoneRoot {
		bodyPadH = 14
		bodyGap = 8
		listGap = 4
	}
	ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Padding(topPadding, bodyPadH, 6, bodyPadH).Gap(bodyGap).Children(func() {
		a.renderAgentSidebarHeader(c, t, p, m, tx)

		if !a.hasRemoteHosts() && len(a.agent.index.Projects) == 0 {
			ui.Column(c.Key("sidebar-no-projects")).Grow(1).Padding(6, 10).Children(func() {
				ui.Text(c, tx.AgentNoProjectsHint()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Section)
			})
			a.renderAgentSidebarFooter(c, t, p, tones, tx)
			return
		}

		if strings.TrimSpace(a.agent.searchQuery) != "" {
			a.renderAgentSidebarSearchResults(c, t, p, m, tx, activeSessionID)
			a.renderAgentSidebarFooter(c, t, p, tones, tx)
			return
		}

		working, pinned, recents, scheduled, older, settled, _ := a.agentSidebarShelfBucketsCached(c.Now())
		recents = a.keepActiveSidebarRecent(activeSessionID, recents)
		listWrap := ui.Box(c.Key("sidebar-projects-wrap")).Grow(1).MinHeight(0).MinWidth(0)
		listWrap.Children(func() {
			list := agentSidebarScroll(c, "sidebar-projects-scroll", &a.agent.sidebarListScroll)
			previews := agentSidebarPreviewRequests{}
			if a.useTouchUI(c) && list.PullToRefresh(&a.agent.sidebarRefresh) {
				a.triggerSidebarPullRefresh()
			}
			lastSidebarH := ui.Local(c.Root(), "sidebar-last-viewport-h", func() float32 { return 0 })
			viewportH := list.LayoutBounds().H
			if viewportH > 0 {
				*lastSidebarH = viewportH
			} else if *lastSidebarH > 0 {
				viewportH = *lastSidebarH
			} else if _, winH := c.Size(); winH > topPadding+110 {
				viewportH = winH - topPadding - 110
			}
			scrollY := a.agent.sidebarListScroll.Y
			listPadBottom := float32(0)
			if usesTouchControls(c) {
				listPadBottom = 10
			}
			list.Children(func() {
				ui.Column(c.Key("sidebar-session-lists")).MinHeight(viewportH).MinWidth(0).Padding(0, 0, listPadBottom, 0).Gap(listGap).Shrink(0).Children(func() {
					curY := float32(0)
					rowH := a.sidebarSessionRowHeight(c, m, false)
					hdrH := a.sidebarShelfHeaderHeight()
					shelfGap := float32(2)
					if phoneRoot {
						shelfGap = 6
					}
					if len(pinned) > 0 {
						a.renderAgentPinnedShelf(c, t, p, sideTones, m, tx, pinned, activeSessionID, &previews, scrollY, viewportH, curY)
						curY += hdrH + float32(len(pinned))*(rowH+shelfGap) + listGap
					}
					a.renderAgentRecentsShelf(c, t, p, sideTones, m, tx, activeSessionID, recents, len(pinned)+len(working)+len(scheduled)+len(older)+len(settled) == 0, &previews, scrollY, viewportH, curY)
					if len(recents) > 0 {
						curY += hdrH + float32(len(recents))*(rowH+shelfGap) + listGap
					}
					ui.Spacer(c)
					drawerHdrH := a.touchControlSize(c, agentSidebarRowHeight)
					if len(working) > 0 {
						a.renderAgentWorkingDrawer(c, t, p, sideTones, m, tx, working, activeSessionID, &previews, scrollY, viewportH, curY)
						curY += 4 + drawerHdrH + listGap
						if a.agent.workingExpanded {
							curY += 1 + float32(len(working))*rowH + float32(max(0, len(working)-1))*2
						}
					}
					if len(scheduled) > 0 {
						a.renderAgentScheduledDrawer(c, t, p, sideTones, m, tx, scheduled, activeSessionID, &previews, scrollY, viewportH, curY)
						curY += 4 + drawerHdrH + listGap
						if a.agent.scheduledExpanded {
							curY += 1 + float32(len(scheduled))*rowH + float32(max(0, len(scheduled)-1))*2
						}
					} else {
						a.agent.scheduledExpanded = false
					}
					if len(older) > 0 {
						a.renderAgentOlderDrawer(c, t, p, sideTones, m, tx, older, activeSessionID, &previews, scrollY, viewportH, curY)
						curY += 4 + drawerHdrH + listGap
						if a.agent.olderExpanded {
							curY += 1 + float32(len(older))*rowH + float32(max(0, len(older)-1))*2
						}
					} else {
						a.agent.olderExpanded = false
					}
					if len(settled) > 0 || a.agent.settledExpanded {
						a.renderAgentSettledDrawer(c, t, p, sideTones, m, tx, settled, activeSessionID, &previews, scrollY, viewportH, curY)
					}
				})
			})
			if phoneRoot {
				a.renderMobileTopScrollEdge(c, "sidebar-top-edge", p.Canvas, 16)
			}
			a.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
		})
		a.renderAgentSidebarFooter(c, t, p, tones, tx)
	})
}

type sidebarBucketsCacheState struct {
	valid      bool
	sig        uint64
	ageMinute  int64
	working    []agentsvc.Session
	pinned     []agentsvc.Session
	recentsAll []agentsvc.Session
	recents    []agentsvc.Session
	scheduled  []agentsvc.Session
	older      []agentsvc.Session
	settled    []agentsvc.Session
	anyRunning bool
}

// virtualRowRange computes the visible [first, last) window of a fixed-height
// row list inside a scroll container, plus exact top and bottom spacer heights
// so ScrollState.MaxY remains identical to rendering every row.
func virtualRowRange(scrollY, viewH, sectionY, rowH, gap float32, n int, overscan float32) (first, last int, topH, botH float32, active bool) {
	if n <= 16 || viewH <= 0 || rowH <= 0 {
		return 0, n, 0, 0, false
	}
	stride := rowH + gap
	if stride <= 0 {
		return 0, n, 0, 0, false
	}
	totalH := float32(n)*rowH + float32(max(0, n-1))*gap
	relTop := scrollY - sectionY - overscan
	relBot := scrollY + viewH - sectionY + overscan
	if relBot <= 0 || relTop >= totalH {
		return 0, 0, totalH, 0, true
	}
	first = int(relTop / stride)
	if first < 0 {
		first = 0
	}
	last = int(relBot/stride) + 1
	if last > n {
		last = n
	}
	if first >= last {
		return 0, 0, totalH, 0, true
	}
	if first == 0 && last == n {
		return 0, n, 0, 0, false
	}
	if first > 0 {
		topH = max(0, float32(first)*stride-gap)
	}
	if last < n {
		botH = max(0, float32(n-last)*stride-gap)
	}
	return first, last, topH, botH, true
}

func (a *app) sidebarSessionRowHeight(c *ui.Context, m UIMetrics, compact bool) float32 {
	phoneRoot := a.usesPhoneSessionRoot()
	if compact {
		h := agentSettledRowHeight(c, m)
		if phoneRoot {
			h = max(48, h)
		}
		return h
	}
	if phoneRoot {
		return max(58, m.FontSize*2+28)
	}
	return agentSessionCardHeight(m)
}

func (a *app) sidebarShelfHeaderHeight() float32 {
	if a.usesPhoneSessionRoot() {
		return 28
	}
	return 20
}

func (a *app) sidebarBucketsSignature() uint64 {
	var h uint64 = 14695981039346656037
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
	}
	mixStr := func(s string) {
		mix(uint64(len(s)))
		for i := 0; i < len(s); i++ {
			h ^= uint64(s[i])
			h *= 1099511628211
		}
	}
	mix(uint64(a.agent.index.Revision))
	mix(uint64(len(a.agent.index.Sessions)))
	mix(uint64(len(a.agent.projectFilterIDs)))
	mixStr(a.agent.machineFilterID)
	// Order-independent hash for projectFilterIDs map.
	var filterXOR uint64
	for pid := range a.agent.projectFilterIDs {
		var ph uint64 = 14695981039346656037
		for i := 0; i < len(pid); i++ {
			ph ^= uint64(pid[i])
			ph *= 1099511628211
		}
		filterXOR ^= ph
	}
	mix(filterXOR)
	for i := range a.agent.index.Sessions {
		s := &a.agent.index.Sessions[i]
		mixStr(s.ID)
		mixStr(s.ProjectID)
		mixStr(s.Status)
		mixStr(s.Title)
		mixStr(s.Branch)
		mixStr(s.PinOrderKey)
		mixStr(s.ScheduledTaskID)
		mix(uint64(s.UpdatedAt))
		mix(uint64(s.CreatedAt))
		mix(uint64(s.PendingCount))
		mix(uint64(s.BackgroundTaskCount))
		mix(uint64(s.BackgroundTaskStalledSinceMs))
		var flags uint64
		if s.HasUnread {
			flags |= 1
		}
		if s.BackgroundWakeupPending {
			flags |= 2
		}
		if s.PinnedAt != nil {
			flags |= 4
			mix(uint64(*s.PinnedAt))
		}
		if s.TitlePending {
			flags |= 8
		}
		if s.SettledAt != nil {
			flags |= 16
			mix(uint64(*s.SettledAt))
		}
		if s.IsHiddenChild() {
			flags |= 32
		}
		if s.TurnStartedAt != nil {
			flags |= 64
			mix(uint64(*s.TurnStartedAt))
		}
		mix(flags)
		if sv := a.agent.sessions[s.ID]; sv != nil {
			mix(uint64(len(sv.pendingRequests)))
		}
	}
	return h
}

func (a *app) agentSidebarShelfBucketsCached(now time.Time) (working, pinned, recents, scheduled, older, settled []agentsvc.Session, anyRunning bool) {
	sig := a.sidebarBucketsSignature()
	ageMin := now.Unix() / 60
	cache := &a.agent.sidebarBucketsCache
	if cache.valid && cache.sig == sig {
		if cache.ageMinute != ageMin {
			cache.recents, cache.older = a.splitSidebarRecentsByAge(now, cache.recentsAll)
			cache.ageMinute = ageMin
		}
		return cache.working, cache.pinned, cache.recents, cache.scheduled, cache.older, cache.settled, cache.anyRunning
	}
	working, pinned, recentsAll, scheduled, settled, anyRunning := a.agentSidebarShelfBucketsFull()
	recents, older = a.splitSidebarRecentsByAge(now, recentsAll)
	*cache = sidebarBucketsCacheState{
		valid:      true,
		sig:        sig,
		ageMinute:  ageMin,
		working:    working,
		pinned:     pinned,
		recentsAll: recentsAll,
		recents:    recents,
		scheduled:  scheduled,
		older:      older,
		settled:    settled,
		anyRunning: anyRunning,
	}
	return working, pinned, recents, scheduled, older, settled, anyRunning
}

func (a *app) renderAgentSidebarVirtualRows(
	c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, tx locales.Messages,
	sessions []agentsvc.Session, activeSessionID, keyPrefix string,
	compact bool, trackRecentPos bool, previews *agentSidebarPreviewRequests,
	scrollY, viewH, rowsTopY, rowGap float32,
) {
	n := len(sessions)
	if n == 0 {
		return
	}
	rowH := a.sidebarSessionRowHeight(c, m, compact)
	overscan := max(float32(280), viewH*0.55)
	first, last, topH, botH, virtual := virtualRowRange(scrollY, viewH, rowsTopY, rowH, rowGap, n, overscan)
	if virtual && a.agent.renamingSessionID != "" {
		// Keep the inline rename input mounted whenever a row in this shelf is being renamed.
		for i := range sessions {
			if sessions[i].ID == a.agent.renamingSessionID {
				first, last, topH, botH, virtual = 0, n, 0, 0, false
				break
			}
		}
	}
	if !virtual {
		for i, sess := range sessions {
			pos := -1
			if trackRecentPos {
				pos = i
			}
			a.renderAgentSessionRow(c, t, p, m, tx, sess, sess.ID == activeSessionID, keyPrefix, false, pos, previews)
		}
		return
	}
	if first == last {
		if topH > 0 {
			ui.Box(c.Key(keyPrefix + "vpad-all")).FillWidth().Height(topH).Shrink(0)
		}
		return
	}
	if topH > 0 {
		ui.Box(c.Key(keyPrefix + "vpad-top")).FillWidth().Height(topH).Shrink(0)
	}
	for i := first; i < last; i++ {
		pos := -1
		if trackRecentPos {
			pos = i
		}
		a.renderAgentSessionRow(c, t, p, m, tx, sessions[i], sessions[i].ID == activeSessionID, keyPrefix, false, pos, previews)
	}
	if botH > 0 {
		ui.Box(c.Key(keyPrefix + "vpad-bot")).FillWidth().Height(botH).Shrink(0)
	}
}

func agentSidebarScroll(c *ui.Context, key string, scroll *ui.ScrollState) ui.Element {
	list := ui.Scroll(c.Key(key)).Grow(1).MinHeight(0).MinWidth(0).TrackScroll(scroll)
	if usesTouchControls(c) {
		list.ScrollbarAxes(false, true)
		return list
	}
	// Avoid MaskLinearGradient on the always-visible sidebar scroll container:
	// gradient clip masks force CPU software ClipMask rasterization on every
	// rounded child inside the sidebar on every frame of every workspace page.
	list.Scrollbars(false)
	return list
}

// Keep the focused row in place while it is still in Recents.
func (a *app) keepActiveSidebarRecent(activeID string, recents []agentsvc.Session) []agentsvc.Session {
	recentIndex := slices.IndexFunc(recents, func(sess agentsvc.Session) bool { return sess.ID == activeID })
	if recentIndex < 0 {
		a.agent.sidebarRecentSessionID = ""
		return recents
	}
	if a.agent.sidebarRecentSessionID != activeID {
		a.agent.sidebarRecentSessionID = activeID
		a.agent.sidebarRecentPosition = recentIndex
		return recents
	}
	if position := a.agent.sidebarRecentPosition; position != recentIndex {
		cloned := slices.Clone(recents)
		sess := cloned[recentIndex]
		cloned = slices.Delete(cloned, recentIndex, recentIndex+1)
		return slices.Insert(cloned, min(position, len(cloned)), sess)
	}
	return recents
}

func (a *app) renderAgentPinnedShelf(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	pinned []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	rowGap := float32(2)
	if a.usesPhoneSessionRoot() {
		rowGap = 6
	}
	rowsTopY := sectionY + a.sidebarShelfHeaderHeight() + rowGap
	ui.Column(c.Key("sidebar-pinned-section")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
		a.renderAgentShelfHeader(c, sideTones, m, "sidebar-pinned-hdr", tx.SidebarPinnedShelf())
		a.renderAgentSidebarVirtualRows(c, t, p, m, tx, pinned, activeSessionID, "pin-sess-", false, false, previews, scrollY, viewH, rowsTopY, rowGap)
	})
}

func (a *app) renderAgentRecentsShelf(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	activeSessionID string, recents []agentsvc.Session, showEmptyHint bool, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	rowGap := float32(2)
	if a.usesPhoneSessionRoot() {
		rowGap = 6
	}
	if len(recents) > 0 {
		rowsTopY := sectionY + a.sidebarShelfHeaderHeight() + rowGap
		ui.Column(c.Key("sidebar-recents-section")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
			a.renderAgentShelfHeader(c, sideTones, m, "sidebar-recents-hdr", tx.SidebarRecentsShelf())
			a.renderAgentSidebarVirtualRows(c, t, p, m, tx, recents, activeSessionID, "sess-", false, true, previews, scrollY, viewH, rowsTopY, rowGap)
		})
	} else if showEmptyHint {
		ui.Row(c.Key("sidebar-empty-sessions")).Padding(8, 10).MinWidth(0).Children(func() {
			ui.Text(c, tx.AgentNoSessionsHint()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Meta)
		})
	}
}

func (a *app) splitSidebarRecentsByAge(now time.Time, recents []agentsvc.Session) (recent, older []agentsvc.Session) {
	for _, sess := range recents {
		tsMs := max(sess.UpdatedAt, sess.CreatedAt)
		if tsMs > 0 && a.sidebarSessionPendingCount(sess) == 0 && now.Sub(time.UnixMilli(tsMs)) >= 24*time.Hour {
			older = append(older, sess)
			continue
		}
		recent = append(recent, sess)
	}
	return recent, older
}

func (a *app) renderAgentScheduledDrawer(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	scheduled []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	const rowGap = 2
	group := a.agentSidebarDrawer(c, p, "sidebar-scheduled-drawer")
	prog := a.agentProgress(group, "sched-open", a.agent.scheduledExpanded, c)
	rowsTopY := sectionY + 3 + a.touchControlSize(c, agentSidebarRowHeight) + 1
	group.Children(func() {
		a.renderAgentDrawerHeader(c, t, p, sideTones, m, "sidebar-scheduled-hdr", tx.SidebarScheduledShelf(), len(scheduled), prog, func() {
			a.agent.scheduledExpanded = !a.agent.scheduledExpanded
		})
		if a.agent.scheduledExpanded || prog > 0.005 {
			clip := ui.Column(c.Key("sidebar-scheduled-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-scheduled-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					a.renderAgentSidebarVirtualRows(c, t, p, m, tx, scheduled, activeSessionID, "sched-sess-", false, false, previews, scrollY, viewH, rowsTopY, rowGap)
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, float32(len(scheduled))*(a.sidebarSessionRowHeight(c, m, false)+rowGap)-rowGap)
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!a.agent.scheduledExpanded)
			}
		}
	})
}

func (a *app) renderAgentOlderDrawer(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	older []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	const rowGap = 2
	group := a.agentSidebarDrawer(c, p, "sidebar-older-drawer")
	prog := a.agentProgress(group, "older-open", a.agent.olderExpanded, c)
	rowsTopY := sectionY + 3 + a.touchControlSize(c, agentSidebarRowHeight) + 1
	group.Children(func() {
		a.renderAgentDrawerHeader(c, t, p, sideTones, m, "sidebar-older-hdr", tx.SidebarOlderShelf(), len(older), prog, func() {
			a.agent.olderExpanded = !a.agent.olderExpanded
		})
		if a.agent.olderExpanded || prog > 0.005 {
			clip := ui.Column(c.Key("sidebar-older-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-older-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					a.renderAgentSidebarVirtualRows(c, t, p, m, tx, older, activeSessionID, "older-sess-", false, false, previews, scrollY, viewH, rowsTopY, rowGap)
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, float32(len(older))*(a.sidebarSessionRowHeight(c, m, false)+rowGap)-rowGap)
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!a.agent.olderExpanded)
			}
		}
	})
}

func (a *app) renderAgentWorkingDrawer(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	working []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	const rowGap = 2
	group := a.agentSidebarDrawer(c, p, "sidebar-working-section")
	prog := a.agentProgress(group, "work-open", a.agent.workingExpanded, c)
	rowsTopY := sectionY + 3 + a.touchControlSize(c, agentSidebarRowHeight) + 1
	group.Children(func() {
		a.renderAgentDrawerHeader(c, t, p, sideTones, m, "sidebar-working-hdr", tx.SidebarWorkingShelf(), len(working), prog, func() {
			a.agent.workingExpanded = !a.agent.workingExpanded
		})
		if a.agent.workingExpanded || prog > 0.005 {
			clip := ui.Column(c.Key("sidebar-working-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-working-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					a.renderAgentSidebarVirtualRows(c, t, p, m, tx, working, activeSessionID, "work-sess-", false, false, previews, scrollY, viewH, rowsTopY, rowGap)
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, float32(len(working))*(a.sidebarSessionRowHeight(c, m, false)+rowGap)-rowGap)
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!a.agent.workingExpanded)
			}
		}
	})
}

type sidebarSessionPriority int

const (
	sidebarNeedsInput sidebarSessionPriority = iota
	sidebarUnreadFailure
	sidebarUnreadResult
	sidebarOrdinarySession
)

func (a *app) sidebarSessionPendingCount(sess agentsvc.Session) int {
	if sv := a.agent.sessions[sess.ID]; sv != nil {
		return max(sess.PendingCount, len(sv.pendingRequests))
	}
	return sess.PendingCount
}

func sidebarPriority(sess agentsvc.Session, pending int) sidebarSessionPriority {
	switch {
	case pending > 0:
		return sidebarNeedsInput
	case sess.HasUnread && sess.Status == "error":
		return sidebarUnreadFailure
	case sess.HasUnread && sess.Status != "running" && sess.Status != "interrupted":
		return sidebarUnreadResult
	default:
		return sidebarOrdinarySession
	}
}

func agentSessionHasActiveWork(sess agentsvc.Session) bool {
	return sess.HasActiveWork()
}

func (a *app) agentSidebarShelfBuckets() (working, pinned, recents, settled []agentsvc.Session, anyRunning bool) {
	working, pinned, recents, _, settled, anyRunning = a.agentSidebarShelfBucketsFull()
	return working, pinned, recents, settled, anyRunning
}

func (a *app) agentSidebarShelfBucketsFull() (working, pinned, recents, scheduled, settled []agentsvc.Session, anyRunning bool) {
	for _, sess := range a.agent.index.Sessions {
		if sess.IsHiddenChild() {
			continue
		}
		if isUntouchedEmptySession(sess) {
			continue
		}
		if !a.agentIsSessionInScope(sess) {
			continue
		}
		running := agentSessionHasActiveWork(sess)
		anyRunning = anyRunning || running
		switch {
		case sess.PinnedAt != nil:
			pinned = append(pinned, sess)
		case sess.SettledAt != nil:
			settled = append(settled, sess)
		case strings.TrimSpace(sess.ScheduledTaskID) != "":
			scheduled = append(scheduled, sess)
		case running:
			working = append(working, sess)
		default:
			recents = append(recents, sess)
		}
	}
	slices.SortStableFunc(working, func(a, b agentsvc.Session) int {
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	// Order keys are scoped to the host that stores them.
	slices.SortStableFunc(pinned, func(a, b agentsvc.Session) int {
		ah, _ := splitServerEntityID(a.ID)
		bh, _ := splitServerEntityID(b.ID)
		switch {
		case ah == bh:
			return agentsvc.ComparePinnedSessions(a, b)
		case ah == localServerID:
			return -1
		case bh == localServerID:
			return 1
		default:
			return strings.Compare(ah, bh)
		}
	})
	slices.SortStableFunc(recents, func(first, second agentsvc.Session) int {
		priorityA := sidebarPriority(first, a.sidebarSessionPendingCount(first))
		priorityB := sidebarPriority(second, a.sidebarSessionPendingCount(second))
		if priorityA != priorityB {
			return int(priorityA - priorityB)
		}
		if first.UpdatedAt != second.UpdatedAt {
			if first.UpdatedAt > second.UpdatedAt {
				return -1
			}
			return 1
		}
		if first.CreatedAt != second.CreatedAt {
			if first.CreatedAt > second.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(first.ID, second.ID)
	})
	slices.SortStableFunc(scheduled, func(first, second agentsvc.Session) int {
		runA := agentSessionHasActiveWork(first)
		runB := agentSessionHasActiveWork(second)
		if runA != runB {
			if runA {
				return -1
			}
			return 1
		}
		priorityA := sidebarPriority(first, a.sidebarSessionPendingCount(first))
		priorityB := sidebarPriority(second, a.sidebarSessionPendingCount(second))
		if priorityA != priorityB {
			return int(priorityA - priorityB)
		}
		if first.UpdatedAt != second.UpdatedAt {
			if first.UpdatedAt > second.UpdatedAt {
				return -1
			}
			return 1
		}
		if first.CreatedAt != second.CreatedAt {
			if first.CreatedAt > second.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(first.ID, second.ID)
	})
	slices.SortStableFunc(settled, func(a, b agentsvc.Session) int {
		var sa, sb int64
		if a.SettledAt != nil {
			sa = *a.SettledAt
		}
		if b.SettledAt != nil {
			sb = *b.SettledAt
		}
		if sa != sb {
			if sa > sb {
				return -1
			}
			return 1
		}
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return working, pinned, recents, scheduled, settled, anyRunning
}

// renderCodexDisclosureChevron centers codexChevronRight inside a box whose
// height matches uiIconSize so mygo's Column layout does not pin the 16-DIP
// symbol to the top edge and shift its center downward.
func renderAgentDisclosureChevron(c *ui.Context, width, scale, degrees float32, color ui.Color) {
	box := ui.Box(c).Size(width, uiIconSize).Center().Shrink(0)
	if scale > 0 && scale != 1 {
		box.Scale(scale, scale)
	}
	if degrees != 0 {
		box.Rotate(degrees)
	}
	box.Children(func() {
		agentChevronRight.standardView(c, color)
	})
}

func renderAgentTraceChevron(c *ui.Context, degrees float32, color ui.Color) {
	box := ui.Box(c).Size(11, uiIconSize).Center().Shrink(0).Scale(0.70, 0.70)
	if degrees != 0 {
		box.Rotate(degrees)
	}
	box.Children(func() {
		agentTraceChevronRight.standardView(c, color)
	})
}

func agentTraceLabelColor(dark bool, p uiPalette, active bool) ui.Color {
	if active {
		return p.Text.Alpha(0.84)
	}
	if dark {
		return p.Text.Alpha(0.54)
	}
	return p.Text.Alpha(0.52)
}

func agentTraceMetaColor(dark bool, p uiPalette, active bool) ui.Color {
	if active {
		return p.Text.Alpha(0.68)
	}
	if dark {
		return p.Text.Alpha(0.46)
	}
	return p.Text.Alpha(0.44)
}

func (a *app) renderAgentDrawerHeader(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics,
	key, label string, count int, prog float32, onToggle func(),
) {
	hdrH := a.touchControlSize(c, agentSidebarRowHeight)
	hdr := ui.ButtonBase(c.Key(key)).FillWidth().Height(hdrH).Radius(8).Padding(0, 8, 0, 8).Gap(4).
		AlignItems(ui.Center).Justify(ui.Start).Label(label)
	tone := sideTones.Section
	countTone := sideTones.Meta
	chevronTone := sideTones.Meta
	if hdr.Pressed() {
		hdr.Background(p.Pressed)
		tone = p.Text
		countTone = sideTones.Section
		chevronTone = sideTones.Section
	} else if touchHover(c, hdr) {
		tone = p.Text
		countTone = sideTones.Section
		chevronTone = sideTones.Section
	}
	applyTouchPressScale(c, hdr, 0.98, a.agentMotionDisabled(c))
	hdr.Children(func() {
		ui.Text(c, label).FontSize(max(11, m.FontSize-1.5)).FontWeight(500).TextColor(tone).Grow(1).MinWidth(0).SingleLine()
		ui.Text(c, strconv.Itoa(count)).FontSize(max(11, m.FontSize-1.5)).FontWeight(400).FontFeatures("tnum").TextColor(countTone).SingleLine().Shrink(0)
		renderAgentDisclosureChevron(c, 16, 0.78, prog*90, chevronTone)
	})
	if onToggle != nil {
		hdr.OnClick(func() {
			a.touchHapticSelection(c)
			onToggle()
		})
	}
}

func (a *app) renderAgentShelfHeader(c *ui.Context, sideTones agentSidebarTones, m UIMetrics, key, label string) {
	if a.usesPhoneSessionRoot() {
		ui.Row(c.Key(key)).Height(28).Padding(4, 4, 2, 4).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(sideTones.Section).SingleLine().Grow(1).MinWidth(0)
		})
		return
	}
	ui.Row(c.Key(key)).Height(20).Padding(0, 8).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(max(11, m.FontSize-2)).FontWeight(500).TextColor(sideTones.Section).SingleLine().Grow(1).MinWidth(0)
	})
}

func (a *app) agentSidebarDrawer(c *ui.Context, p uiPalette, key string) ui.Element {
	return ui.Column(c.Key(key)).MinWidth(0).Shrink(0).Padding(3, 0, 1, 0).Gap(1)
}

func (a *app) renderAgentSettledDrawer(c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages, settled []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests, scrollY, viewH, sectionY float32) {
	group := a.agentSidebarDrawer(c, p, "sidebar-settled-drawer")
	prog := a.agentProgress(group, "settled-open", a.agent.settledExpanded, c)
	rowsTopY := sectionY + 3 + a.touchControlSize(c, agentSidebarRowHeight) + 1
	group.Children(func() {
		a.renderAgentDrawerHeader(c, t, p, sideTones, m, "sidebar-settled-hdr", tx.SidebarSettledShelf(), len(settled), prog, func() {
			a.agent.settledExpanded = !a.agent.settledExpanded
		})

		if a.agent.settledExpanded || prog > 0.005 {
			const rowGap = 1
			clip := ui.Column(c.Key("sidebar-settled-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-settled-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					if len(settled) == 0 {
						ui.Row(c.Key("sidebar-settled-empty")).Height(28).Padding(0, 10).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.AgentSettledEmpty()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Meta).SingleLine()
						})
					} else {
						a.renderAgentSidebarVirtualRows(c, t, p, m, tx, settled, activeSessionID, "settled-sess-", true, false, previews, scrollY, viewH, rowsTopY, rowGap)
					}
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, float32(len(settled))*(a.sidebarSessionRowHeight(c, m, true)+rowGap)-rowGap)
				clip.Height(max(28, contentH) * prog).ClipY().Opacity(max(0, prog)).IgnoreInput(!a.agent.settledExpanded)
			}
		}
	})
}

func (a *app) renderAgentSidebarFooter(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages) {
	phoneRoot := a.usesPhoneSessionRoot()
	buttonSize := workspaceControlSize(c, 32)
	btnRadius := float32(8)
	barH := buttonSize + 10
	padTop := float32(5)
	if phoneRoot {
		btnRadius = 10
		barH = buttonSize + 12
		padTop = 7
	}
	disableMotion := a.agentMotionDisabled(c)
	footer := ui.Row(c.Key("sidebar-footer")).Height(barH).Shrink(0).Padding(padTop, 0, 5, 0).
		AlignItems(ui.Center)
	footer.Children(func() {
		if phoneRoot {
			ui.Box(c.Key("phone-root-footer-hairline")).Absolute().Left(-14).Right(-14).Top(0).Height(0.5).
				Background(p.Border.Alpha(0.65)).IgnoreInput(true)
		}
		leftRow := ui.Row(c.Key("sidebar-footer-left")).Grow(1).MinWidth(buttonSize).AlignItems(ui.Center)
		leftRow.Children(func() {
			appBtn := ui.ButtonBase(c.Key("sidebar-theme-toggle")).Size(buttonSize, buttonSize).Radius(btnRadius).Center().
				Label(tx.SidebarToggleAppearance()).Tooltip(tx.SidebarToggleAppearance())
			if appBtn.Pressed() {
				appBtn.Background(p.Pressed)
			} else if touchHover(c, appBtn) {
				appBtn.Background(p.Hover)
			}
			applyTouchPressScale(c, appBtn, 0.92, disableMotion)
			appIcon := agentMoonIcon
			if t.Dark {
				appIcon = agentSunIcon
			}
			appBtn.Children(func() {
				appIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, appBtn) || appBtn.Pressed()))
			})
			appBtn.OnClick(func() {
				a.touchHapticSelection(c)
				if t.Dark {
					a.prefs.Interface.Scheme = 1
				} else {
					a.prefs.Interface.Scheme = 2
				}
				a.preferencesChanged()
			})
		})

		const actionGap = 4
		desktop := a.isDesktopPlatform()
		ui.Row(c.Key("sidebar-footer-right")).MinWidth(0).Gap(actionGap).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if desktop {
				a.renderSidebarUpdateButton(c, t, p, tx)
				a.drainCreationMain()
			}

			hasPendingCrash := a.feedback.pendingCrash != nil
			fbLabel := tx.SidebarSendFeedback()
			if hasPendingCrash {
				fbLabel = tx.FeedbackSidebarCrashTooltip()
			}
			fbBtn := ui.ButtonBase(c.Key("sidebar-feedback-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(fbLabel).Tooltip(fbLabel)
			if fbBtn.Pressed() || a.feedback.open {
				fbBtn.Background(p.Pressed)
			} else if touchHover(c, fbBtn) {
				fbBtn.Background(p.Hover)
			}
			applyTouchPressScale(c, fbBtn, 0.92, disableMotion)
			fbBtn.Children(func() {
				feedbackIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, fbBtn) || fbBtn.Pressed() || a.feedback.open))
				if hasPendingCrash {
					ui.Box(c.Key("sidebar-feedback-crash-dot")).Absolute().Top(5).Right(5).Size(6, 6).Radius(3).
						Background(p.Warning).IgnoreInput(true)
				}
			})
			fbBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.compactSidebarOpen = false
				a.openFeedbackDialogWithTrigger(hasPendingCrash, false, "sidebar")
			})

			if desktop {
				a.renderExtensionSidebarActions(c, t, p, buttonSize, btnRadius, actionGap, disableMotion)
			}

			usageBtn := ui.ButtonBase(c.Key("sidebar-usage-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(tx.SidebarOpenUsage()).Tooltip(tx.SidebarOpenUsage())
			if usageBtn.Pressed() || a.usage.open {
				usageBtn.Background(p.Pressed)
			} else if touchHover(c, usageBtn) {
				usageBtn.Background(p.Hover)
			}
			applyTouchPressScale(c, usageBtn, 0.92, disableMotion)
			usageBtn.Children(func() {
				usageIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, usageBtn) || usageBtn.Pressed() || a.usage.open))
			})
			usageBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.openUsage()
			})

			cfgBtn := ui.ButtonBase(c.Key("sidebar-settings-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(tx.SidebarOpenSettings()).Tooltip(tx.SidebarOpenSettings())
			if cfgBtn.Pressed() {
				cfgBtn.Background(p.Pressed)
			} else if touchHover(c, cfgBtn) {
				cfgBtn.Background(p.Hover)
			}
			applyTouchPressScale(c, cfgBtn, 0.92, disableMotion)
			cfgBtn.Children(func() {
				settingsIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, cfgBtn) || cfgBtn.Pressed()))
			})
			cfgBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.compactSidebarOpen = false
				a.openSettings()
			})
		})
	})
}

func formatSidebarDuration(tx locales.Messages, elapsed time.Duration) string {
	sec := int(elapsed.Seconds())
	if sec < 0 {
		sec = 0
	}
	if sec < 60 {
		return tx.SidebarDurationSeconds(strconv.Itoa(sec))
	}
	mins := sec / 60
	if mins < 60 {
		return tx.SidebarDurationMinutes(strconv.Itoa(mins))
	}
	hours := mins / 60
	return tx.SidebarDurationHoursMinutes(strconv.Itoa(hours), strconv.Itoa(mins%60))
}

func formatSidebarRelativeAge(tx locales.Messages, now time.Time, tsMs int64) string {
	if tsMs <= 0 {
		return tx.SidebarRelativeNow()
	}
	d := now.Sub(time.UnixMilli(tsMs))
	if d < time.Minute {
		return tx.SidebarRelativeNow()
	}
	if d < time.Hour {
		return tx.SidebarRelativeMinutes(strconv.Itoa(int(d.Minutes())))
	}
	if d < 24*time.Hour {
		return tx.SidebarRelativeHours(strconv.Itoa(int(d.Hours())))
	}
	return tx.SidebarRelativeDays(strconv.Itoa(int(d.Hours() / 24)))
}

func (a *app) sidebarChromeIconTone(t *ui.Theme, p uiPalette, active bool) ui.Color {
	if active {
		return p.Text
	}
	if a.material == 0 {
		return p.Text.Alpha(chromeMuted(t.Dark))
	}
	return p.Muted
}

// projectDisplayName returns the user-facing name for a project. The Creation
// Mode workspace is stored as the internal creation project "Kong", but every
// surface presents it as the mode name, translated at render time so a live
// language switch updates it without touching the stored project.
func (a *app) projectDisplayName(tx locales.Messages, proj agentsvc.Project) string {
	if proj.IsCreation() {
		return tx.CreationSessionTitle()
	}
	if name := strings.TrimSpace(proj.Name); name != "" {
		return name
	}
	if proj.RootPath != "" {
		return filepath.Base(proj.RootPath)
	}
	return tx.AgentProjectFolder()
}

func projectBadgeColors(dark bool, p uiPalette, name string) (bg, fg ui.Color) {
	def := uiColors(dark)
	if p.Canvas.A == 0 {
		p = def
	}
	pick := func(v, fb ui.Color) ui.Color {
		if v.A == 0 {
			return fb
		}
		return v
	}
	_, secondary, tertiary := pixelAccents(dark, p)
	seeds := [6]ui.Color{
		pick(p.Success, def.Success),
		pick(p.Info, def.Info),
		secondary,
		pick(p.Accent, def.Accent),
		pick(p.Warning, def.Warning),
		tertiary,
	}
	key := strings.ToLower(strings.TrimSpace(name))
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	seed := seeds[int(h%uint32(len(seeds)))]
	if dark {
		bg = p.Canvas.Mix(seed, 0.20)
		fg = seed.Mix(ui.Hex("#ffffff"), 0.28)
	} else {
		bg = p.Canvas.Mix(seed, 0.14)
		fg = seed.Mix(pick(p.Text, def.Text), 0.14)
	}
	bg.A = 255
	fg.A = 255
	return bg, fg
}

func renderProjectMonogram(c *ui.Context, dark bool, p uiPalette, name string, size, radius, fontSize float32, errState bool) {
	bg, fg := projectBadgeColors(dark, p, name)
	if errState {
		bg = p.DangerContainer
		fg = p.Danger
	}
	ui.Box(c).Size(size, size).Radius(radius).Center().Shrink(0).Background(bg).Children(func() {
		ui.Text(c, projectMonogram(name)).FontSize(fontSize).FontWeight(700).TextColor(fg).SingleLine()
	})
}

func renderMutedProjectMonogram(c *ui.Context, p uiPalette, name string, size, radius, fontSize float32) {
	bg := p.Text.Alpha(0.06)
	fg := p.Text.Alpha(0.42)
	ui.Box(c).Size(size, size).Radius(radius).Center().Shrink(0).Background(bg).Children(func() {
		ui.Text(c, projectMonogram(name)).FontSize(fontSize).FontWeight(600).TextColor(fg).SingleLine()
	})
}

func sidebarEngineBrandColor(engine string, dark bool, fallback ui.Color, emphasized, compactRest bool) ui.Color {
	if compactRest {
		return fallback
	}
	alpha := float32(0.72)
	if dark {
		alpha = 0.80
	}
	if emphasized {
		alpha = 0.92
	}
	switch normalizeFavoriteAgentID(engine) {
	case agentsvc.EngineCodex, "openai":
		if dark {
			return ui.Hex("#7c6df0").Alpha(alpha)
		}
		return ui.Hex("#6c63ff").Alpha(alpha)
	case "claudecode", "claude":
		return ui.Hex("#d97757").Alpha(alpha)
	case agentsvc.EngineAntigravity:
		return ui.Hex("#5b87bf").Alpha(alpha)
	case "gemini", "geminicli":
		return ui.Hex("#4c8bf5").Alpha(alpha)
	case "grok":
		if dark {
			return ui.Hex("#a5b4fc").Alpha(alpha)
		}
		return ui.Hex("#4f46e5").Alpha(alpha)
	case "opencode":
		return ui.Hex("#5b9bbd").Alpha(alpha)
	case "pi":
		return ui.Hex("#4d9f8a").Alpha(alpha)
	case "cursor":
		if dark {
			return ui.Hex("#8ea6c2").Alpha(alpha)
		}
		return ui.Hex("#6b7f99").Alpha(alpha)
	case "muse":
		return ui.Hex("#0866ff").Alpha(alpha)
	default:
		if emphasized {
			return fallback.Alpha(0.88)
		}
		return fallback
	}
}

func (a *app) agentAnySessionRunning() bool {
	for _, s := range a.agent.index.Sessions {
		if agentSessionHasActiveWork(s) {
			return true
		}
	}
	return false
}

// codexSidebarHeaderHeight is the height of the single-row sidebar toolbar
// (search field and right-hand action icon buttons).
const agentSidebarHeaderHeight float32 = 30

// codexSidebarRowHeight is the shared height for single-line sidebar drawer headers.
// Two-line session cards size themselves via agentSessionCardHeight.
const agentSidebarRowHeight float32 = 26

func (a *app) renderAgentSidebarHeader(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, tx locales.Messages) {
	phoneRoot := a.usesPhoneSessionRoot()
	searchH := workspaceControlSize(c, agentSidebarHeaderHeight)
	btnSize := workspaceControlSize(c, 28)
	fieldRadius := float32(6)
	headerPadH := float32(2)
	headerGap := float32(4)
	if phoneRoot {
		searchH = max(searchH, 44)
		btnSize = max(btnSize, 44)
		fieldRadius = 11
		headerPadH = 0
		headerGap = 6
	}
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)
	tones := a.agentChatTones(t, p)
	sideTones := a.agentSidebarTextTones(t, p)
	scopedProjects := a.agentScopedFilterProjects()

	styleIconBtn := func(btn ui.Element, active bool) ui.Color {
		if btn.Pressed() {
			btn.Background(p.Pressed)
			if !disableMotion {
				btn.Scale(0.95, 0.95)
			}
		} else if btn.Hovered() || active {
			btn.Background(surf.RowHover)
		} else if phoneRoot {
			btn.Background(surf.RowHover.Alpha(0.75))
		}
		return a.sidebarChromeIconTone(t, p, btn.Hovered() || btn.Pressed() || active)
	}

	headerRow := ui.Row(c.Key("sidebar-header")).
		Bind(&a.agent.sidebarHeaderHandle).
		FillWidth().Shrink(0).Padding(0, headerPadH, 0, headerPadH).Gap(headerGap).
		AlignItems(ui.Center).MinWidth(0)
	headerRow.Children(func() {
		searchFocused := a.agent.searchHandle.Focused(c)
		searchBox := ui.Row(c.Key("sidebar-search-box")).
			Grow(1).MinWidth(0).Height(searchH).Radius(fieldRadius).
			Padding(0, func() float32 {
				if phoneRoot {
					return 11
				}
				return 7
			}()).Gap(7).AlignItems(ui.Center)
		searchHovered := searchBox.Hovered()
		if searchFocused {
			focusBg := surf.RowHover
			if !t.Dark {
				if a.material == 0 {
					focusBg = ui.RGBA(255, 255, 255, 0.78)
				} else {
					focusBg = p.SurfaceRaised
				}
			}
			searchBox.Background(focusBg).Border(1, p.Accent.Alpha(0.55))
		} else if phoneRoot {
			bg := surf.RowHover
			if !t.Dark {
				bg = p.SurfaceSubtle
			}
			searchBox.Background(bg).Border(0.5, p.Border.Alpha(0.65))
		} else if searchHovered || usesTouchControls(c) {
			searchBox.Background(surf.RowHover)
		}
		searchBox.Children(func() {
			iconTone := sideTones.Meta
			if searchFocused || searchHovered {
				iconTone = p.Text
			}
			agentSearchIcon.standardView(c, iconTone).Shrink(0)
			searchFont := m.FontSize + 1
			if phoneRoot {
				searchFont = max(15, m.FontSize+1.5)
			}
			in := ui.TextInputBase(c.Key("sidebar-search-in"), &a.agent.searchQuery).
				Bind(&a.agent.searchHandle).
				Grow(1).FillHeight().MinWidth(0).
				FontSize(searchFont).FontWeight(500).
				TextColor(p.Text).PlaceholderColor(sideTones.Meta).
				Placeholder(tx.SidebarSearchPlaceholder()).
				Label(tx.SidebarSearchLabel())
			if a.agent.searchPendingFocus {
				a.agent.searchPendingFocus = false
				a.agent.searchHandle.Focus()
			}
			in.OnChange(func() {
				a.agent.searchHighlightIdx = 0
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				matches := a.agentMatchingSessions(a.agent.searchQuery)
				switch k.Key {
				case ui.KeyDown:
					if len(matches) > 0 {
						a.agent.searchHighlightIdx = (a.agent.searchHighlightIdx + 1) % len(matches)
						return true
					}
				case ui.KeyUp:
					if len(matches) > 0 {
						a.agent.searchHighlightIdx = (a.agent.searchHighlightIdx - 1 + len(matches)) % len(matches)
						return true
					}
				case ui.KeyEnter:
					if k.Mods == 0 && len(matches) > 0 {
						idx := a.agent.searchHighlightIdx
						if idx < 0 || idx >= len(matches) {
							idx = 0
						}
						a.compactSidebarOpen = false
						a.bindActivePaneToSession(matches[idx].ID)
						return true
					}
				case ui.KeyEscape:
					if a.agent.searchQuery != "" {
						a.agent.searchQuery = ""
						a.agent.searchHighlightIdx = 0
						return true
					}
				}
				return false
			})

			if a.agent.searchQuery != "" {
				clearSize := workspaceControlSize(c, 18)
				clr := ui.ButtonBase(c.Key("sidebar-search-clear")).Size(clearSize, clearSize).Radius(4).Center().Shrink(0).
					KeepFocus().Label(tx.SidebarSearchClear()).Tooltip(tx.SidebarSearchClear())
				if clr.Pressed() {
					clr.Background(p.Pressed)
				} else if clr.Hovered() {
					clr.Background(p.Hover)
				}
				clr.Children(func() {
					closeIcon.standardView(c, a.sidebarChromeIconTone(t, p, clr.Hovered() || clr.Pressed()))
				})
				clr.OnClick(func() {
					a.agent.searchQuery = ""
					a.agent.searchHighlightIdx = 0
					a.agent.searchHandle.Focus()
				})
			}
		})

		a.renderSidebarFilterScopeChip(c, p, sideTones, m, tx, scopedProjects)

		hasProjects := len(a.agent.index.Projects) > 0 || a.hasRemoteHosts()
		ui.Row(c.Key("sidebar-header-actions")).Shrink(0).Gap(func() float32 {
			if phoneRoot {
				return 6
			}
			return 2
		}()).AlignItems(ui.Center).Children(func() {
			if usesTouchControls(c) {
				palBtn := ui.ButtonBase(c.Key("sidebar-quick-palette")).
					Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
					Label(tx.PaletteTitle()).Tooltip(tx.PaletteTitle())
				palTone := styleIconBtn(palBtn, false)
				palBtn.Children(func() {
					(iconRef{symbol: "command"}).standardView(c, palTone)
				})
				palBtn.OnClick(func() {
					a.compactSidebarOpen = false
					a.openQuickPalette(false)
				})
			}
			if hasProjects {
				filterLabel := tx.SidebarProjectFilter()
				if len(scopedProjects) == 1 {
					filterLabel = tx.SidebarProjectFilterActive(a.projectDisplayName(tx, scopedProjects[0]))
				} else if len(scopedProjects) > 1 {
					filterLabel = tx.SidebarProjectFilterMulti(strconv.Itoa(len(scopedProjects)))
				} else if len(a.agent.projectFilterIDs) > 0 {
					filterLabel = tx.SidebarProjectFilterMulti(strconv.Itoa(len(a.agent.projectFilterIDs)))
				}
				machineFiltered := a.agent.machineFilterID != ""
				if machineFiltered {
					machine := a.serverLabel(a.agent.machineFilterID)
					if len(a.agent.projectFilterIDs) == 0 {
						filterLabel = tx.SidebarMachineFilterActive(machine)
					} else {
						filterLabel += " · " + machine
					}
				}

				filterBtn := ui.ButtonBase(c.Key("sidebar-project-filter")).
					Bind(&a.agent.projectFilterBtnHandle).
					Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
					Label(filterLabel).Tooltip(filterLabel)
				filterIconTone := styleIconBtn(filterBtn, a.agent.projectFilterOpen)
				filterBtn.Children(func() {
					syncPending := a.agentPendingOpActive(c, agentPendingOpKey(agentPendingSync, a.agent.selectedProjectID))
					switch {
					case syncPending:
						renderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
					case len(scopedProjects) == 1:
						renderProjectMonogram(c, t.Dark, p, scopedProjects[0].Name, 16, 4, 8.5, false)
					case len(scopedProjects) >= 2:
						cutoutBg := p.SurfaceSubtle
						if a.material == 0 {
							if t.Dark {
								cutoutBg = p.Canvas
							} else {
								cutoutBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.55)
							}
							cutoutBg.A = 255
						}
						ui.Box(c).Size(22, 16).Shrink(0).Children(func() {
							ui.Box(c).Absolute().Left(0).Top(1).Size(14, 14).Children(func() {
								renderProjectMonogram(c, t.Dark, p, scopedProjects[0].Name, 14, 3.5, 7.5, false)
							})
							ui.Box(c).Absolute().Left(6).Top(0).Size(16, 16).Radius(4.5).
								Background(cutoutBg).Center().Children(func() {
								renderProjectMonogram(c, t.Dark, p, scopedProjects[1].Name, 14, 3.5, 7.5, false)
							})
						})
					case machineFiltered:
						sidebarMachineIcon.standardView(c, p.Accent)
					default:
						agentListFilterIcon.standardView(c, filterIconTone)
					}
				})
				filterBtn.OnClick(func() {
					next := !a.agent.projectFilterOpen
					a.agent.projectFilterOpen = next
					if next {
						a.agent.machineFilterPicking = false
						a.agent.resetProjectFilterSearch()
						a.agent.projectFilterPendingFocus = true
						a.agent.projectFilterOpenedAt = c.Now()
					}
				})
				a.renderAgentProjectFilterPopover(c, t, p, tones, m, tx, filterBtn, headerRow)

				addBtn := ui.ButtonBase(c.Key("sidebar-add-project")).
					Size(btnSize, btnSize).Radius(fieldRadius).Center().Shrink(0).
					Label(tx.AgentAddProject()).Tooltip(tx.AgentAddProject())
				addTone := styleIconBtn(addBtn, false)
				applyTouchPressScale(c, addBtn, 0.92, disableMotion)
				addBtn.Children(func() {
					agentFolderPlusIcon.standardView(c, addTone)
				})
				addBtn.OnClick(func() {
					a.touchHapticSelection(c)
					a.agent.projectFilterOpen = false
					a.agentOpenProjectPicker("")
				})
				if a.hasRemoteHosts() {
					folderIc := agentFolderPlusIcon
					remoteIc := sidebarMachineIcon
					addItems := []phoneActionSheetItem{{
						label: tx.AgentAddProject(),
						icon:  &folderIc,
						run: func() {
							a.agent.projectFilterOpen = false
							a.agentOpenProjectPicker("")
						},
					}}
					for _, rec := range a.remoteHostsSnapshot() {
						hostRec := rec
						if hostRec.Disabled {
							continue
						}
						conn, ok := a.remoteConnSnapshot(hostRec.ID)
						if !ok || !conn.connected {
							continue
						}
						addItems = append(addItems, phoneActionSheetItem{
							label: tx.RemoteOpenFolderOnHost(displayHostLabel(hostRec.Label)),
							icon:  &remoteIc,
							run: func() {
								a.agent.projectFilterOpen = false
								a.openRemoteProjectPicker(hostRec.ID, "")
							},
						})
					}
					a.attachAdaptiveContextMenu(c, p, addBtn, "sidebar-add-project-actions", tx.AgentAddProject(), addItems)
				}
			}

			if !a.useTouchUI(c) {
				newTip := tx.AgentNewSession()
				sc := a.shortcutDisplayFor("session.new")
				if usesTouchControls(c) {
					sc = ""
				}
				if sc != "" {
					newTip += "  " + sc
				}
				newBtn := ui.ButtonBase(c.Key("sidebar-new-session")).
					Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
					Label(tx.SidebarNewChat()).Tooltip(newTip)
				newTone := styleIconBtn(newBtn, false)
				newBtn.Children(func() {
					agentSquarePenIcon.standardView(c, newTone)
				})
				newBtn.OnClick(func() {
					a.compactSidebarOpen = false
					a.agent.projectFilterOpen = false
					a.triggerShortcutNewSession()
				})
			}
		})
	})
}

func (a *app) renderSidebarFilterScopeChip(c *ui.Context, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages, projects []agentsvc.Project) {
	var scope []string
	if machine := a.agent.machineFilterID; machine != "" {
		scope = append(scope, a.serverLabel(machine))
	}
	switch count := len(a.agent.projectFilterIDs); {
	case count == 1 && len(projects) == 1:
		scope = append(scope, a.projectDisplayName(tx, projects[0]))
	case count > 0:
		scope = append(scope, tx.SidebarFilterProjectCount(count))
	}
	if len(scope) == 0 {
		return
	}

	text := strings.Join(scope, " · ")
	label := tx.SidebarClearFilterScope(text)
	chip := ui.ButtonBase(c.Key("sidebar-clear-scope")).
		MaxWidthPercent(30).MinWidth(0).Shrink(1).Height(workspaceControlSize(c, 22)).
		Padding(0, 4, 0, 6).Gap(2).Radius(6).AlignItems(ui.Center).KeepFocus().
		Label(label).Tooltip(label).Background(p.Text.Alpha(0.07))
	switch {
	case chip.Pressed():
		chip.Background(p.Pressed)
	case chip.Hovered():
		chip.Background(p.Hover)
	}
	chip.Children(func() {
		ui.Text(c, text).FontSize(max(11, m.FontSize-2)).FontWeight(500).
			TextColor(sideTones.Section).SingleLine().Ellipsis("…").MinWidth(0)
		closeIcon.standardView(c, sideTones.Section).Shrink(0)
	})
	chip.OnClick(a.agentClearSidebarFilters)
}

func (a *app) renderAgentProjectFilterPopover(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, m UIMetrics, tx locales.Messages, triggerAnchor, layoutAnchor ui.Element) {
	surf := a.agentSurfaces(t, p)
	services := c.Services()
	disableMotion := a.agentMotionDisabled(c)

	phonePopoverOrSheet(c, "sidebar-project-filter-sheet", triggerAnchor, &a.agent.projectFilterOpen, tx.SidebarProjectFilter(),
		surf.PopoverBg, surf.PopoverBorder, nil, func(panel ui.Element, sheet bool) {
		if !sheet {
			headerW := a.agent.sidebarHeaderHandle.Bounds(c).W
			if headerW <= 0 {
				winW, _ := c.Size()
				headerW = max(float32(200), a.effectiveSidebarWidth(winW)-20)
			}
			panelW := max(float32(200), min(float32(364), headerW))
			panel.Column().Width(panelW).MaxHeight(340).Margin(5, 0, 0, 0).Padding(5).Gap(2).Radius(11).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).AttachEdgeMargin(8).
				Label(tx.SidebarProjectFilter())
			if t.Dark {
				panel.Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.42))
			} else {
				panel.Shadow(0, 10, 28, -2, ui.RGBA(15, 15, 22, 0.13))
			}
			if a.prefs.Interface.Layout == 2 {
				panel.AttachTo(layoutAnchor, ui.AnchorBottomEnd, ui.AnchorTopEnd)
			} else {
				panel.AttachTo(layoutAnchor, ui.AnchorBottomStart, ui.AnchorTopStart)
			}

			if !disableMotion && !a.agent.projectFilterOpenedAt.IsZero() {
				raw := c.Now().Sub(a.agent.projectFilterOpenedAt).Seconds() / 0.135
				if raw < 1 {
					if raw < 0 {
						raw = 0
					}
					u := 1 - math.Pow(1-raw, 3)
					panel.Opacity(float32(0.62+0.38*u)).Translate(0, float32(-3*(1-u)))
					c.AnimationFrame()
				}
			}
		}

		if !a.agent.projectFilterOpen && !sheet {
			return
		}

		c.OnWindowShortcut(0, ui.KeyEscape, func() { a.agent.projectFilterOpen = false })
		if a.hasRemoteHosts() {
			if a.agent.machineFilterPicking {
				a.renderSidebarMachineChoices(c, t, p, tones, m, tx)
				return
			}
			a.renderSidebarMachineScope(c, t, p, tones, m, tx)
		}
		projectsInScope := func(query string) []agentsvc.Project {
			return slices.DeleteFunc(a.agentFilteredProjects(query), func(proj agentsvc.Project) bool {
				sid, _ := splitServerEntityID(proj.ID)
				return !a.agentIsMachineInScope(sid)
			})
		}
		filtered := projectsInScope(a.agent.projectFilterQuery)
		type folderAction struct {
			serverID string
			label    string
		}
		var folderActions []folderAction
		if a.agentIsMachineInScope(localServerID) {
			folderActions = append(folderActions, folderAction{localServerID, tx.AgentAddProject()})
		}
		for _, rec := range a.remoteHostsSnapshot() {
			if rec.Disabled || !a.agentIsMachineInScope(rec.ID) {
				continue
			}
			if conn, ok := a.remoteConnSnapshot(rec.ID); ok && conn.connected {
				folderActions = append(folderActions, folderAction{rec.ID, tx.RemoteOpenFolderOnHost(a.serverLabel(rec.ID))})
			}
		}
		openFolder := func(serverID string) {
			a.agent.projectFilterOpen = false
			a.openRemoteProjectPicker(serverID, "")
		}
		totalActions := 1 + len(filtered) + len(folderActions)
		if a.agent.projectFilterHighlight >= totalActions {
			a.agent.projectFilterHighlight = totalActions - 1
		}

		runHighlightAction := func(curFiltered []agentsvc.Project, idx int, shift bool) bool {
			total := 1 + len(curFiltered) + len(folderActions)
			if idx < 0 || idx >= total {
				return false
			}
			if idx == 0 {
				a.agentSelectProjectFilter("", false)
				return true
			}
			if idx <= len(curFiltered) {
				a.agentSelectProjectFilter(curFiltered[idx-1].ID, shift)
				return true
			}
			openFolder(folderActions[idx-1-len(curFiltered)].serverID)
			return true
		}

		searchRowH := a.touchControlSize(c, 30)
		searchRow := ui.Row(c.Key("project-filter-search-in-box")).FillWidth().Height(searchRowH).Padding(0, 8).Gap(8).AlignItems(ui.Center)
		if sheet {
			searchRow.Radius(10).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
		}
		searchRow.Children(func() {
			ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
				agentSearchIcon.standardView(c, tones.Tertiary)
			})
			in := ui.TextInputBase(c.Key("project-filter-search-in"), &a.agent.projectFilterQuery).
				Bind(&a.agent.projectFilterSearchHandle).
				Grow(1).MinWidth(0).
				FontSize(m.FontSize).FontWeight(500).
				TextColor(p.Text).PlaceholderColor(tones.Tertiary).
				Placeholder(tx.SidebarProjectSearchPlaceholder()).
				Label(tx.SidebarProjectSearchPlaceholder())
			if a.agent.projectFilterPendingFocus {
				a.agent.projectFilterPendingFocus = false
				if !sheet {
					a.agent.projectFilterSearchHandle.Focus(c)
				}
			}
			in.OnChange(func() {
				if q := strings.TrimSpace(a.agent.projectFilterQuery); q != "" && len(projectsInScope(q)) > 0 {
					a.agent.projectFilterHighlight = 1
				} else {
					a.agent.projectFilterHighlight = -1
				}
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyDown:
					if a.agent.projectFilterHighlight < 0 {
						a.agent.projectFilterHighlight = 0
					} else {
						a.agent.projectFilterHighlight = (a.agent.projectFilterHighlight + 1) % totalActions
					}
					return true
				case ui.KeyUp:
					if a.agent.projectFilterHighlight < 0 {
						a.agent.projectFilterHighlight = totalActions - 1
					} else {
						a.agent.projectFilterHighlight = (a.agent.projectFilterHighlight - 1 + totalActions) % totalActions
					}
					return true
				case ui.KeyEnter:
					curFiltered := filtered
					idx := a.agent.projectFilterHighlight
					curQ := k.Text()
					if curQ != a.agent.projectFilterQuery {
						curFiltered = projectsInScope(curQ)
						idx = -1
					}
					if idx < 0 && strings.TrimSpace(curQ) != "" && len(curFiltered) > 0 {
						idx = 1
					}
					return runHighlightAction(curFiltered, idx, k.Mods&ui.Shift != 0)
				case ui.KeyEscape:
					a.agent.projectFilterOpen = false
					return true
				}
				return false
			})
			if a.agent.projectFilterQuery != "" {
				clrSz := float32(16)
				if sheet || a.useTouchUI(c) {
					clrSz = 36
				}
				clr := ui.ButtonBase(c.Key("project-filter-search-clear")).
					Size(clrSz, clrSz).Radius(6).Center().Shrink(0).KeepFocus().
					Label(tx.SidebarSearchClear()).Tooltip(tx.SidebarSearchClear())
				if clr.Pressed() {
					clr.Background(p.Pressed)
				} else if touchHover(c, clr) {
					clr.Background(surf.RowHover)
				}
				applyTouchPressScale(c, clr, 0.92, disableMotion)
				clr.Children(func() {
					closeIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, clr) || clr.Pressed()))
				})
				clr.OnClick(func() {
					a.touchHapticLight(c)
					a.agent.resetProjectFilterSearch()
					a.agent.projectFilterSearchHandle.Focus(c)
				})
			}
		})

		if !sheet {
			ui.Box(c).Height(1).FillWidth().Margin(2, 2).Background(surf.PopoverBorder)
		}

		activePill := p.Accent.Mix(surf.PopoverBg, 0.88)
		hlIdx := a.agent.projectFilterHighlight
		if a.agent.projectFilterShownQuery != a.agent.projectFilterQuery {
			// The query changed the rows: the first shows from the top.
			a.agent.projectFilterShownQuery = a.agent.projectFilterQuery
			a.agent.projectFilterShown = ""
		}

		filterRowH := workspaceControlSize(c, 30)
		if sheet {
			filterRowH = max(filterRowH, 44)
		}
		type projectFilterScrollKey struct{}
		filterScroll := ui.Local(c.Root(), projectFilterScrollKey{}, func() ui.ScrollState { return ui.ScrollState{} })
		filterScrollEl := ui.Scroll(c.Key("project-filter-scroll")).TrackScroll(filterScroll).Grow(1).MinHeight(0)
		filterViewH := filterScrollEl.LayoutBounds().H
		if filterViewH <= 0 {
			filterViewH = 360
		}
		filterScrollEl.Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				allSelected := len(a.agent.projectFilterIDs) == 0
				allBtn := ui.ButtonBase(c.Key("project-filter-all")).FillWidth().Height(filterRowH).Radius(8).
					Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
					Label(tx.SidebarAllProjects()).AccessSelected(allSelected)
				if hlIdx == 0 && a.agent.projectFilterShown != "all" {
					// The highlight moved to it: it scrolls into view once.
					a.agent.projectFilterShown = "all"
					allBtn.ScrollIntoView()
				}
				switch {
				case allBtn.Pressed():
					allBtn.Background(p.Pressed)
				case allSelected:
					allBtn.Background(surf.RowSelected)
				case touchHover(c, allBtn) || hlIdx == 0:
					allBtn.Background(surf.RowHover)
				}
				applyTouchPressScale(c, allBtn, 0.98, disableMotion)
				allBtn.Children(func() {
					ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
						agentFolderIcon.standardView(c, tones.Secondary)
					})
					lbl := ui.Text(c, tx.SidebarAllProjects()).FontSize(max(12, m.FontSize-0.5)).
						Grow(1).MinWidth(0).SingleLine().TextColor(p.Text)
					if allSelected {
						lbl.FontWeight(500)
					} else {
						lbl.FontWeight(400)
					}
					ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
						if allSelected {
							agentCheckIcon.standardView(c, p.Accent)
						}
					})
				})
				allBtn.OnClick(func() {
					a.touchHapticSelection(c)
					a.agentSelectProjectFilter("", false)
				})

				if len(filtered) == 0 {
					ui.Row(c).Padding(8, 8).Children(func() {
						ui.Text(c, tx.SidebarNoMatchingProjects()).FontSize(max(12, m.FontSize-1)).TextColor(tones.Tertiary).SingleLine()
					})
				} else {
					first, last, topPad, botPad, _ := virtualRowRange(filterScroll.Y, filterViewH, filterRowH+2, filterRowH, 2, len(filtered), max(float32(140), filterViewH*0.5))
					// Keep keyboard-highlighted row mounted so ScrollIntoView works.
					if hlProj := hlIdx - 1; hlProj >= 0 && hlProj < len(filtered) && (hlProj < first || hlProj >= last) {
						first, last, topPad, botPad = 0, len(filtered), 0, 0
					}
					if topPad > 0 {
						ui.Box(c.Key("filter-proj-top")).FillWidth().Height(topPad).Shrink(0)
					}
					for i := first; i < last; i++ {
						proj := filtered[i]
						isVirtualCreation := proj.ID == virtualCreationProjectID
						inScope := !isVirtualCreation && a.agent.projectFilterIDs[proj.ID]
						pinned := !isVirtualCreation && proj.PinnedAt != nil
						rowIdx := 1 + i
						rowH := filterRowH
						row := ui.Row(c.Key("filter-proj-row-" + proj.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center).MinWidth(0)
						if hlIdx == rowIdx && a.agent.projectFilterShown != "proj-"+proj.ID {
							// The highlight moved to it: it scrolls into view once.
							a.agent.projectFilterShown = "proj-" + proj.ID
							row.ScrollIntoView()
						}
						rowHovered := touchHover(c, row)
						showPin := !isVirtualCreation && (pinned || rowHovered || usesTouchControls(c) || sheet)
						pinSize := float32(20)
						if usesTouchControls(c) || sheet {
							pinSize = 36
						}

						projSID, _ := splitServerEntityID(proj.ID)
						canRevealProj := !isVirtualCreation && a.canOpenInLocalHostShell(projSID)

						projMenuTitle := a.projectDisplayName(tx, proj)
						projCopy := proj
						a.attachAdaptiveContextMenuLazy(c, p, row, "filter-proj-actions-"+proj.ID, projMenuTitle, func() []phoneActionSheetItem {
							newSessIc := agentSquarePenIcon
							pinProjIc := agentPinIcon
							if pinned {
								pinProjIc = agentPinSlashIcon
							}
							revealIc := folderIcon
							copyPathIc := copyIcon
							removeIc := agentTrashIcon
							projMenuItems := []phoneActionSheetItem{{
								label: tx.AgentNewSession(),
								icon:  &newSessIc,
								run: func() {
									a.agent.projectFilterOpen = false
									a.setRememberedNewSessionProjectID(projCopy.ID)
									a.agentCreateSession(projCopy.ID, "")
								},
							}}
							if !isVirtualCreation {
								pinLbl := tx.AgentPinProject()
								if pinned {
									pinLbl = tx.AgentUnpinProject()
								}
								projMenuItems = append(projMenuItems, phoneActionSheetItem{
									label: pinLbl,
									icon:  &pinProjIc,
									run: func() {
										a.agentToggleProjectPin(projCopy.ID)
									},
								})
								if canRevealProj && a.runtimeReady && projCopy.RootPath != "" {
									rootPath := projCopy.RootPath
									projMenuItems = append(projMenuItems, phoneActionSheetItem{
										label: tx.FilePreviewRevealInFinder(),
										icon:  &revealIc,
										run: func() {
											go mygo.Shell.ShowItemInFolder(rootPath)
										},
									})
								}
								if projCopy.RootPath != "" {
									rootPath := projCopy.RootPath
									projMenuItems = append(projMenuItems, phoneActionSheetItem{
										label: tx.AgentCopyPath(),
										icon:  &copyPathIc,
										run: func() {
											services.WriteClipboard(rootPath)
										},
									})
								}
								if !projCopy.IsCreation() {
									projID := projCopy.ID
									projMenuItems = append(projMenuItems,
										phoneActionSheetItem{separator: true},
										phoneActionSheetItem{
											label:       tx.AgentRemoveProject(),
											icon:        &removeIc,
											destructive: true,
											run: func() {
												if len(a.agentUserProjects()) <= 1 {
													a.agent.projectFilterOpen = false
												}
												a.agentRemoveProject(projID)
											},
										},
									)
								}
							}
							return projMenuItems
						})
						row.Children(func() {
							rowTip := displayHomePath(proj.RootPath)
							if isVirtualCreation {
								rowTip = tx.CreationSidebarTooltip()
							}
							projLabel := a.projectDisplayName(tx, proj)
							if a.agent.machineFilterID == "" && a.hasRemoteHosts() && !isVirtualCreation {
								projLabel = a.serverLabel(projSID) + " · " + projLabel
							}
							rowBtn := ui.ButtonBase(c.Key("filter-proj-"+proj.ID)).FillHeight().Grow(1).MinWidth(0).
								Radius(8).Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
								Label(projLabel).Tooltip(rowTip).AccessSelected(inScope)
							switch {
							case rowBtn.Pressed():
								rowBtn.Background(p.Pressed)
							case inScope:
								rowBtn.Background(activePill)
							case rowHovered || hlIdx == rowIdx:
								rowBtn.Background(surf.RowHover)
							}
							applyTouchPressScale(c, rowBtn, 0.98, disableMotion)
							rowBtn.Children(func() {
								ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
									renderProjectMonogram(c, t.Dark, p, proj.Name, 18, 4.5, 9.5, false)
								})
								lbl := ui.Text(c, projLabel).FontSize(max(12, m.FontSize-0.5)).
									Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
								if inScope {
									lbl.FontWeight(500)
								}
								if showPin {
									ui.Box(c).Width(pinSize + 2).Height(1).Shrink(0)
								}
								ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
									if inScope {
										agentCheckIcon.standardView(c, p.Accent)
									}
								})
							})
							rowBtn.OnClick(func() {
								a.touchHapticSelection(c)
								multi := rowBtn.ClickModifiers()&ui.Shift != 0
								a.agentSelectProjectFilter(proj.ID, multi)
							})

							if showPin {
								pinLbl := tx.AgentPinProject()
								if pinned {
									pinLbl = tx.AgentUnpinProject()
								}
								pinRight := float32(8)
								if inScope {
									pinRight = 28
								}
								pb := ui.ButtonBase(c.Key("filter-pin-"+proj.ID)).
									Absolute().Right(pinRight).Top((rowH-pinSize)/2).Size(pinSize, pinSize).Radius(6).Center().
									Label(pinLbl).Tooltip(pinLbl)
								if pb.Pressed() {
									pb.Background(p.Pressed)
								} else if touchHover(c, pb) {
									pb.Background(p.Hover)
								}
								applyTouchPressScale(c, pb, 0.90, disableMotion)
								icon := agentPinIcon
								tone := tones.Tertiary
								if pinned {
									tone = p.Accent
									if touchHover(c, pb) || pb.Pressed() {
										icon = agentPinSlashIcon
										tone = p.Text
									} else {
										icon = agentPinFillIcon
									}
								} else if touchHover(c, pb) || pb.Pressed() {
									tone = p.Text
								}
								pb.Children(func() { icon.standardView(c, tone) })
								pb.OnClick(func() {
									a.touchHapticLight(c)
									a.agentToggleProjectPin(proj.ID)
								})
							}
						})
					}
					if botPad > 0 {
						ui.Box(c.Key("filter-proj-bot")).FillWidth().Height(botPad).Shrink(0)
					}
				}

				if len(folderActions) > 0 {
					ui.Box(c).Height(1).FillWidth().Margin(2, 2).Background(surf.PopoverBorder)
				}
				for i, action := range folderActions {
					key := "project-filter-add-" + action.serverID
					row := ui.ButtonBase(c.Key(key)).FillWidth().Height(filterRowH).Radius(8).
						Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
						Label(action.label)
					highlighted := hlIdx == 1+len(filtered)+i
					if highlighted && a.agent.projectFilterShown != key {
						a.agent.projectFilterShown = key
						row.ScrollIntoView()
					}
					tone := tones.Secondary
					switch {
					case row.Pressed():
						row.Background(p.Pressed)
						tone = p.Text
					case touchHover(c, row) || highlighted:
						row.Background(surf.RowHover)
						tone = p.Text
					}
					applyTouchPressScale(c, row, 0.98, disableMotion)
					row.Children(func() {
						ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
							agentFolderPlusIcon.standardView(c, p.Accent)
						})
						ui.Text(c, action.label).FontSize(max(12, m.FontSize-0.5)).FontWeight(500).TextColor(tone).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					})
					row.OnClick(func() {
						a.touchHapticSelection(c)
						openFolder(action.serverID)
					})
				}
			})
		})
	})
}

func (a *app) renderAgentSidebarSearchResults(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, tx locales.Messages, activeSessionID string) {
	sideTones := a.agentSidebarTextTones(t, p)
	matches := a.agentMatchingSessions(a.agent.searchQuery)
	if len(matches) == 0 {
		ui.Column(c.Key("sidebar-search-empty")).Padding(12, 10).Gap(8).AlignItems(ui.Start).Shrink(0).Children(func() {
			ui.Text(c, tx.SidebarSearchEmpty()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Section)
			if len(a.agent.projectFilterIDs) > 0 || a.agent.machineFilterID != "" {
				label := tx.SidebarShowAllProjects()
				if a.agent.machineFilterID != "" {
					label = tx.SidebarClearFilters()
				}
				widenBtn := ui.Button(c.Key("sidebar-search-widen"), label).
					Height(24).Radius(6).Padding(0, 10).FontSize(max(12, m.FontSize-1))
				widenBtn.OnClick(a.agentClearSidebarFilters)
			}
		})
		return
	}
	hlIdx := a.agent.searchHighlightIdx
	if hlIdx < 0 || hlIdx >= len(matches) {
		hlIdx = 0
	}
	if a.agent.searchShownQuery != a.agent.searchQuery {
		// The query changed the matches: the first shows from the top.
		a.agent.searchShownQuery = a.agent.searchQuery
		a.agent.searchShown = ""
	}
	list := agentSidebarScroll(c, "sidebar-search-scroll", &a.agent.sidebarSearchScroll)
	previews := agentSidebarPreviewRequests{}
	searchViewH := list.LayoutBounds().H
	searchScrollY := a.agent.sidebarSearchScroll.Y
	rowH := a.sidebarSessionRowHeight(c, m, false)
	const searchGap = float32(2)
	list.Children(func() {
		ui.Column(c).Gap(searchGap).MinWidth(0).Children(func() {
			first, last, topH, botH, virtual := virtualRowRange(searchScrollY, searchViewH, 0, rowH, searchGap, len(matches), max(280, searchViewH*0.55))
			if virtual && (hlIdx < first || hlIdx >= last) && a.agent.searchShown != matches[hlIdx].ID {
				// Let the highlighted row mount once so ScrollIntoView brings it into view.
				first, last, topH, botH, virtual = 0, len(matches), 0, 0, false
			}
			if !virtual {
				for i, sess := range matches {
					a.renderAgentSessionRow(c, t, p, m, tx, sess, sess.ID == activeSessionID, "search-sess-", i == hlIdx, -1, &previews)
				}
				return
			}
			if first == last {
				if topH > 0 {
					ui.Box(c.Key("search-sess-vpad-all")).FillWidth().Height(topH).Shrink(0)
				}
				return
			}
			if topH > 0 {
				ui.Box(c.Key("search-sess-vpad-top")).FillWidth().Height(topH).Shrink(0)
			}
			for i := first; i < last; i++ {
				a.renderAgentSessionRow(c, t, p, m, tx, matches[i], matches[i].ID == activeSessionID, "search-sess-", i == hlIdx, -1, &previews)
			}
			if botH > 0 {
				ui.Box(c.Key("search-sess-vpad-bot")).FillWidth().Height(botH).Shrink(0)
			}
		})
	})
	a.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
}

type sidebarSessionColors struct {
	completed, failed, running, pending ui.Color
	pendingBackground                   ui.Color
}

// Session statuses keep their hues across themes, with light and dark values for contrast.
func sidebarSessionStatusColors(dark bool) sidebarSessionColors {
	if dark {
		return sidebarSessionColors{
			completed:         ui.Hex("#34d399"),
			failed:            ui.Hex("#f87171"),
			running:           ui.Hex("#60a5fa"),
			pending:           ui.Hex("#fbbf24"),
			pendingBackground: ui.Hex("#35270f"),
		}
	}
	return sidebarSessionColors{
		completed:         ui.Hex("#15803d"),
		failed:            ui.Hex("#b82835"),
		running:           ui.Hex("#1d5ebd"),
		pending:           ui.Hex("#8a560d"),
		pendingBackground: ui.Hex("#fff1ce"),
	}
}

func sidebarStatusSpritePalette(color ui.Color) uiPalette {
	return uiPalette{Accent: color, PixelSecondary: color, PixelTertiary: color}
}

func agentSessionCardHeight(m UIMetrics) float32 {
	return max(42, m.FontSize*2+16)
}

func agentSettledRowHeight(c *ui.Context, m UIMetrics) float32 {
	return workspaceControlSize(c, max(24, m.FontSize+11))
}

func (a *app) renderAgentSessionRow(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, tx locales.Messages, sess agentsvc.Session, active bool, keyPrefix string, searchHighlighted bool, recentPosition int, previews *agentSidebarPreviewRequests) {
	phoneRoot := a.usesPhoneSessionRoot()
	sessRowH, monogramSize, monogramRadius := agentSessionCardHeight(m), float32(14), float32(3.5)
	if phoneRoot {
		sessRowH = max(58, m.FontSize*2+28)
		monogramSize = 16
		monogramRadius = 4.5
	}
	compact := keyPrefix == "settled-sess-"
	if compact {
		sessRowH, monogramSize, monogramRadius = agentSettledRowHeight(c, m), 14, 3.5
		if phoneRoot {
			sessRowH = max(48, sessRowH)
			monogramSize = 16
			monogramRadius = 4.5
		}
	}
	renameSource := a.agent.renamingSessionSource
	showRename := a.agent.renamingSessionID == sess.ID && (renameSource == "" && keyPrefix == "sess-" || renameSource == keyPrefix)
	if showRename {
		if a.agent.sidebarHoverCardID == sess.ID {
			a.agent.sidebarHoverCardID = ""
			a.agent.sidebarHoverCardSince = time.Time{}
		}
		finish := func(title string) {
			if a.agent.renamingSessionID != sess.ID || a.agent.renamingSessionSource != renameSource {
				return
			}
			a.agent.renamingSessionID = ""
			a.agent.renamingSessionSource = ""
			title = strings.TrimSpace(title)
			if title != "" && title != strings.TrimSpace(a.agent.renameOriginalTitle) && title != strings.TrimSpace(sess.Title) {
				a.agentRenameSession(sess.ID, title)
			}
		}
		ui.Row(c.Key(keyPrefix+"rename-"+sess.ID)).Height(sessRowH).Shrink(0).
			Padding(0, 4, 0, 8).AlignItems(ui.Center).MinWidth(0).Children(func() {
			in := ui.TextInput(c.Key("rename-in-"+sess.ID), &a.agent.renameDraft).
				Grow(1).MinWidth(0).Height(sessRowH).FontSize(m.FontSize).FontWeight(500).
				AutoFocus().
				Placeholder(tx.AgentRenamePlaceholder()).
				Label(tx.AgentRenamePlaceholder())
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					finish(k.Text())
					return true
				}
				if k.Key == ui.KeyEscape {
					finish("")
					return true
				}
				return false
			})
			in.OnUnmount(func() {
				finish(a.agent.renameDraft)
			})
			if in.FocusLeft() {
				// Apply pending text input before reading the draft on blur.
				in.Changed()
				finish(a.agent.renameDraft)
			}
		})
		return
	}

	title := agentSessionTitleText(sess.Title)
	glass := a.material == 0
	sessRadius := float32(6)
	if phoneRoot {
		sessRadius = 12
		if compact {
			sessRadius = 10
		}
	}
	sideTones := a.agentSidebarTextTones(t, p)
	statusColors := sidebarSessionStatusColors(t.Dark)
	pendingCount := a.sidebarSessionPendingCount(sess)
	priority := sidebarPriority(sess, pendingCount)
	statusLabel, statusTip := "", ""
	statusTone := statusColors.completed
	if !active {
		switch priority {
		case sidebarUnreadFailure:
			statusLabel = tx.SidebarUnreadFailure()
			statusTip = tx.AgentUnreadErrorBadgeTooltip()
			statusTone = statusColors.failed
		case sidebarUnreadResult:
			statusLabel = tx.SidebarUnreadResult()
			statusTip = tx.AgentUnreadBadgeTooltip()
		}
	}
	proj, hasProj := a.agentFindProject(sess.ProjectID)
	projLabel := tx.AgentProjectFolder()
	if hasProj && strings.TrimSpace(proj.Name) != "" {
		projLabel = strings.TrimSpace(proj.Name)
	}
	projText := projLabel
	if hasProj {
		projText = a.projectDisplayName(tx, proj)
	}
	sid := agentSessionServerID(sess)
	hostLabel := ""
	if sid != localServerID {
		hostLabel = a.serverLabel(sid)
	}
	services := c.Services()

	if title == "" {
		title = tx.AgentUntitledSession()
	}
	singleProjFiltered := hasProj && len(a.agent.projectFilterIDs) == 1 && a.agent.projectFilterIDs[proj.ID]
	// A running turn, finite background task, or post-task wakeup handoff keeps
	// its session out of every settle/archive affordance: those only make sense
	// once work has stopped. Show the live running timer/spinner while finite
	// background tasks are healthy, switching to the amber Waiting badge only
	// when a background task has gone silent past the stall threshold.
	stalledBackground := sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0
	activelyRunning := !stalledBackground && sess.HasActiveWork()
	waitingBackground := stalledBackground
	turnRunning := activelyRunning || waitingBackground
	if !c.WindowHidden() {
		if activelyRunning {
			startMs := max(sess.UpdatedAt, sess.CreatedAt)
			if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
				startMs = *sess.TurnStartedAt
			}
			var elapsed time.Duration
			if startMs > 0 {
				elapsed = max(0, c.Now().Sub(time.UnixMilli(startMs)))
			}
			if elapsed < time.Minute {
				c.After(time.Second)
			} else {
				rem := time.Minute - (elapsed % time.Minute)
				if rem < time.Second {
					rem = time.Second
				}
				c.After(rem)
			}
		} else if waitingBackground && sess.BackgroundTaskStalledSinceMs > 0 {
			c.After(time.Minute)
		}
	}

	hasPin := sess.PinnedAt != nil
	hasFork := sess.Lineage.ForkedFromID != ""
	titleLineH := max(float32(18), m.FontSize+5)
	metaLineH := max(float32(15), m.FontSize+2)
	pinH := min(workspaceControlSize(c, 16), titleLineH)
	pinW := pinH
	reopenSize := min(sessRowH, workspaceControlSize(c, 20))
	actionLabel := tx.AgentSettleSession()
	actionIcon := agentSettleCheckIcon
	if sess.SettledAt != nil {
		actionLabel = tx.AgentReopenSession()
		actionIcon = agentResetIcon
	}

	surf := a.agentSurfaces(t, p)

	buildSessionRow := func(fgBacking ui.Color, suppressClick func() bool) ui.Element {
		row := ui.Column(c.Key(keyPrefix + "row-" + sess.ID)).MinHeight(sessRowH).Radius(sessRadius).MinWidth(0).Shrink(0)
		if fgBacking.A > 0 {
			row.Background(fgBacking)
		}
		if searchHighlighted && a.agent.searchShown != sess.ID {
			// The highlight moved to it: it scrolls into view once, so the
			// wheel scrolls on past it.
			a.agent.searchShown = sess.ID
			row.ScrollIntoView()
		}
		rowHovered := touchHover(c, row)
		if rowHovered {
			a.agent.hoveredSessionID = sess.ID
			if a.agent.sidebarHoverCardID != sess.ID {
				a.agent.sidebarHoverCardID = sess.ID
				a.agent.sidebarHoverCardSince = c.Now()
			}
			if elapsed := c.Now().Sub(a.agent.sidebarHoverCardSince); elapsed < agentSidebarHoverCardDelay {
				c.After(agentSidebarHoverCardDelay - elapsed)
			}
			row.Bind(&a.agent.sidebarHoverCardAnchor)
			previews.hover = &agentSidebarHoverCardRequest{session: sess}
		} else if a.agent.sidebarHoverCardID == sess.ID {
			a.agent.sidebarHoverCardID = ""
			a.agent.sidebarHoverCardSince = time.Time{}
		}
		showAction := rowHovered && !turnRunning
		a.attachAdaptiveContextMenuLazy(c, p, row, "session-actions-"+keyPrefix+sess.ID, title, func() []phoneActionSheetItem {
			pinLbl := tx.AgentPinSession()
			pinMenuIc := agentPinIcon
			if sess.PinnedAt != nil {
				pinLbl = tx.AgentUnpinSession()
				pinMenuIc = agentPinSlashIcon
			}
			moveUpIc := rdChevronUpIcon
			moveDownIc := rdChevronDownIcon
			settleIc := agentSettleCheckIcon
			if sess.SettledAt != nil {
				settleIc = agentResetIcon
			}
			filterIc := agentListFilterIcon
			copyMenuIc := copyIcon
			renameIc := wsEditIcon
			regenIc := agentSparkIcon
			forkIc := agentForkIcon
			archiveIc := agentArchiveIcon
			sessionMenuItems := []phoneActionSheetItem{{
				label: pinLbl,
				icon:  &pinMenuIc,
				run: func() {
					a.agentToggleSessionPin(sess.ID)
				},
			}}
			if sess.PinnedAt != nil {
				canUp, canDown := a.agentPinnedSessionMoveBounds(sess.ID)
				sessionMenuItems = append(sessionMenuItems,
					phoneActionSheetItem{
						label: tx.AgentMovePinUp(),
						icon:  &moveUpIc,
						run: func() {
							if canUp {
								a.agentMovePinnedSession(sess.ID, -1)
							} else {
								a.actionBlockedToast(tx.AgentMovePinUp(), tx.AgentPinMoveBlockedTop())
							}
						},
					},
					phoneActionSheetItem{
						label: tx.AgentMovePinDown(),
						icon:  &moveDownIc,
						run: func() {
							if canDown {
								a.agentMovePinnedSession(sess.ID, 1)
							} else {
								a.actionBlockedToast(tx.AgentMovePinDown(), tx.AgentPinMoveBlockedBottom())
							}
						},
					},
				)
			}
			if !turnRunning {
				settleLbl := tx.AgentSettleSession()
				if sess.SettledAt != nil {
					settleLbl = tx.AgentReopenSession()
				}
				sessionMenuItems = append(sessionMenuItems, phoneActionSheetItem{
					label: settleLbl,
					icon:  &settleIc,
					run: func() {
						a.agentToggleSessionSettled(sess.ID)
					},
				})
			}
			if hasProj {
				filterLbl := tx.SidebarFilterByProject(a.projectDisplayName(tx, proj))
				if singleProjFiltered {
					filterLbl = tx.SidebarShowAllProjects()
				}
				projID := proj.ID
				sessionMenuItems = append(sessionMenuItems, phoneActionSheetItem{
					label: filterLbl,
					icon:  &filterIc,
					run: func() {
						if singleProjFiltered {
							a.agentClearProjectFilter()
						} else {
							a.agentSelectProjectFilter(projID, false)
						}
					},
				})
			}
			if hasProj && proj.RootPath != "" {
				rootPath := proj.RootPath
				sessionMenuItems = append(sessionMenuItems, phoneActionSheetItem{
					label: tx.AgentCopyPath(),
					icon:  &copyMenuIc,
					run: func() {
						services.WriteClipboard(rootPath)
					},
				})
			}
			if copyID := agentSessionCopyID(sess); copyID != "" {
				sessionMenuItems = append(sessionMenuItems, phoneActionSheetItem{
					label: tx.AgentCopySessionID(),
					icon:  &copyMenuIc,
					run: func() {
						services.WriteClipboard(copyID)
					},
				})
			}
			sessionMenuItems = append(sessionMenuItems, phoneActionSheetItem{
				label: tx.AgentRenameSession(),
				icon:  &renameIc,
				run: func() {
					a.agent.renamingSessionID = sess.ID
					a.agent.renamingSessionSource = keyPrefix
					a.agent.renameOriginalTitle = sess.Title
					a.agent.renameDraft = sess.Title
				},
			})
			regenLbl := tx.AgentRegenerateTitle()
			if sess.TitlePending {
				regenLbl = tx.AgentRegeneratingTitle()
			}
			sessionMenuItems = append(sessionMenuItems,
				phoneActionSheetItem{
					label: regenLbl,
					icon:  &regenIc,
					run: func() {
						if reason := agentTitleRegenBlockedReason(tx, sess, turnRunning); reason != "" {
							a.actionBlockedToast(tx.AgentRegenerateTitle(), reason)
						} else {
							a.agentRegenerateSessionTitle(sess.ID)
						}
					},
				},
				phoneActionSheetItem{
					label: tx.AgentTurnForkAction(),
					icon:  &forkIc,
					run: func() {
						a.agentForkSession(sess.ID, "")
					},
				},
			)
			if !turnRunning {
				sessionMenuItems = append(sessionMenuItems,
					phoneActionSheetItem{separator: true},
					phoneActionSheetItem{
						label:       tx.AgentArchiveSession(),
						icon:        &archiveIc,
						destructive: true,
						run: func() {
							a.requestArchiveSessionWithWorktreeCheck(sess.ID)
						},
					},
				)
			}
			return sessionMenuItems
		})

		row.Children(func() {
			effEngine := sess.EffectiveEngine()
			engineLabel := a.engineDisplayLabel(tx, effEngine)
			branch := strings.TrimSpace(sess.Branch)
			if wtLbl := sidebarSessionWorktreeLabel(sess); wtLbl != "" {
				branch = wtLbl
			} else if branch == "" && hasProj && strings.TrimSpace(proj.RootPath) != "" {
				branch, _ = a.agentCachedGitBranchForProject(proj)
			}
			openSession := func() {
				if suppressClick != nil && suppressClick() {
					return
				}
				a.touchHapticSelection(c)
				a.compactSidebarOpen = false
				if recentPosition >= 0 {
					a.agent.sidebarRecentSessionID = sess.ID
					a.agent.sidebarRecentPosition = recentPosition
				}
				a.enterPhoneThreadView()
				a.bindActivePaneToSession(sess.ID)
			}
		ref := newAgentSessionReference(sess, strings.TrimSpace(proj.Name))
		var btn, content ui.Element
		sessionButton := func() ui.Element {
			btn := ui.ButtonBase(c.Key(keyPrefix + "btn-" + sess.ID)).Label(title).AccessSelected(active).OnClick(openSession)
			btn.Description(engineLabel)
			applyTouchPressScale(c, btn, 0.985, a.agentMotionDisabled(c))
			return btn
		}

		hasUnread := !active && statusLabel != ""
		isError := sess.Status == "error"
		shouldRecede := !phoneRoot && !active && !searchHighlighted && pendingCount == 0 && !hasUnread && !isError
		titleWeight := 500
		if phoneRoot && (active || hasUnread || activelyRunning) {
			titleWeight = 600
		} else if shouldRecede {
			titleWeight = 400
		}
		var labelColor ui.Color
		switch {
		case rowHovered || searchHighlighted || active || pendingCount > 0:
			labelColor = sideTones.TitleActive
		case compact && hasUnread:
			labelColor = sideTones.Section
		case hasUnread:
			labelColor = sideTones.TitleActive
		case isError:
			labelColor = sideTones.TitleFailed
		case compact:
			labelColor = sideTones.Meta
		case phoneRoot:
			labelColor = sideTones.TitleActive
		default:
			labelColor = sideTones.TitleRecede
		}

		monogram := func(size, radius, fontSize float32) {
			renderProjectMonogram(c, t.Dark, p, projLabel, size, radius, fontSize, false)
		}

		styleSidebarRowSurface := func(el ui.Element, pressed bool) {
			if active {
				if glass && !phoneRoot {
					el.LinearGradient(selectionCapsule(t.Dark)).BorderLinearGradient(selectionRim(t.Dark))
				} else {
					cardBg := surf.RowSelected
					cardBorder := p.BorderStrong.Alpha(0.75)
					if !t.Dark {
						cardBg = p.SurfaceRaised
						if cardBg.A == 0 || p.Canvas != ui.Hex("#f6f7fb") {
							cardBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.90)
							cardBg.A = 255
						}
						cardBorder = p.Text.Alpha(0.06)
						if phoneRoot {
							cardBg = cardBg.Mix(p.Accent, 0.05)
							cardBg.A = 255
							cardBorder = p.Accent.Alpha(0.24)
						}
					} else {
						cardBg = p.Text.Alpha(0.11)
						if p.Canvas == ui.Hex("#10131e") {
							cardBg = ui.Hex("#23293e")
						}
						cardBorder = p.Text.Alpha(0.07)
						if phoneRoot {
							cardBg = cardBg.Mix(p.Accent, 0.08)
							cardBorder = p.Accent.Alpha(0.28)
						}
					}
					el.Background(cardBg)
					ui.Box(c).Absolute().Fill().Radius(sessRadius).Border(1, cardBorder).IgnoreInput(true)
				}
			} else if pressed {
				el.Background(p.Pressed)
				if phoneRoot {
					ui.Box(c).Absolute().Fill().Radius(sessRadius).Border(0.5, p.Border.Alpha(0.55)).IgnoreInput(true)
				}
			} else if searchHighlighted {
				el.Background(surf.RowSelected).Border(1, p.Accent.Alpha(0.45))
			} else if rowHovered {
				hoverBg := surf.RowHover
				if !t.Dark {
					if glass {
						hoverBg = ui.RGBA(255, 255, 255, 0.62)
					} else {
						hoverBg = p.SurfaceRaised.Alpha(0.68)
					}
				} else if glass {
					hoverBg = ui.RGBA(255, 255, 255, 0.08)
				} else {
					hoverBg = p.Text.Alpha(0.08)
				}
				el.Background(hoverBg)
			} else if phoneRoot {
				cardBg := p.Text.Alpha(0.045)
				cardBorder := p.Text.Alpha(0.075)
				if !t.Dark {
					cardBg = p.SurfaceRaised
					if cardBg.A == 0 {
						cardBg = ui.Hex("#ffffff")
					}
					cardBorder = p.Text.Alpha(0.07)
				} else if fgBacking.A > 0 {
					cardBg = fgBacking
				}
				el.Background(cardBg)
				ui.Box(c).Absolute().Fill().Radius(sessRadius).Border(0.5, cardBorder).IgnoreInput(true)
			}
		}

		if compact {
			btn = sessionButton().Height(sessRowH).Radius(sessRadius)
			if !a.useTouchUI(c) {
				btn.Drag(ref)
			}
			content = btn
			content.FillWidth().Shrink(0).MinWidth(0).Padding(0, 8, 0, 8).
				Gap(6).AlignItems(ui.Center).Justify(ui.Start).Tooltip(projText)
			showReopen := rowHovered || btn.Focused() || a.useTouchUI(c)
			metaFontSize := max(float32(11), m.FontSize-2)
			compactHostLabel := ""
			if hostLabel != "" && a.agent.machineFilterID == "" {
				compactHostLabel = hostLabel
			}
			tsMs := max(sess.UpdatedAt, sess.CreatedAt)
			age := ""
			if !a.useTouchUI(c) {
				age = formatSidebarRelativeAge(tx, c.Now(), tsMs)
			}
			ageSlotMinW := max(reopenSize-4, metaFontSize*2.1)
			var sepEl, ageSlot ui.Element
			hasSep := false
			content.Children(func() {
				if active || rowHovered {
					monogram(monogramSize, monogramRadius, 7.5)
				} else {
					renderMutedProjectMonogram(c, p, projLabel, monogramSize, monogramRadius, 7.5)
				}
				ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
					if statusTip != "" {
						ui.Box(c.Key(keyPrefix+"unread-"+sess.ID)).Size(5, 5).Radius(1.5).
							Background(statusTone).Label(statusTip).Tooltip(statusTip).Shrink(0)
					}
					ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(max(12, m.FontSize-0.5)).FontWeight(titleWeight).
							SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(labelColor)
					})
					ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4).Children(func() {
						if hasFork {
							forkTone := sideTones.Section
							if active || rowHovered {
								forkTone = sideTones.TitleRecede
							}
							ui.Box(c.Key(keyPrefix+"fork-"+sess.ID)).Size(pinW, pinH).Center().Shrink(0).Children(func() {
								agentForkIcon.standardView(c, forkTone)
							})
						}
						if compactHostLabel != "" {
							displayHost := displayHostLabel(compactHostLabel)
							ui.Row(c).MaxWidth(84).MinWidth(0).Shrink(0).
								AlignItems(ui.Center).Tooltip(tx.SidebarMachineScope(compactHostLabel)).Children(func() {
								ui.Text(c, displayHost).FontSize(metaFontSize).FontWeight(400).
									TextColor(sideTones.Meta).SingleLine().Ellipsis("…").MinWidth(0)
							})
							if age != "" {
								sepEl = ui.Text(c, "·").FontSize(metaFontSize).FontWeight(400).
									TextColor(sideTones.Meta.Alpha(0.55)).SingleLine().Shrink(0)
								hasSep = true
							}
						}
						ageSlot = ui.Row(c).MinWidth(ageSlotMinW).Shrink(0).
							AlignItems(ui.Center).Justify(ui.End)
						ageSlot.Children(func() {
							if age != "" {
								ui.Text(c, age).FontSize(metaFontSize).FontWeight(400).FontFeatures("tnum").
									TextColor(sideTones.Meta).SingleLine().Shrink(0)
							}
						})
					})
				})
			})
			if glass {
				row.Border(selectionRimWidth(t.Dark), ui.Color{})
			}
			styleSidebarRowSurface(row, btn.Pressed())
			reopen := ui.ButtonBase(c.Key(keyPrefix+"reopen-"+sess.ID)).
				Absolute().Right(4).Top((sessRowH-reopenSize)/2).Size(reopenSize, reopenSize).
				Radius(5).Center().Label(tx.AgentReopenSession()).Tooltip(tx.AgentReopenSession())
			if reopen.Pressed() {
				reopen.Background(p.Pressed)
			} else if reopen.Hovered() {
				reopen.Background(p.Hover)
			}
			reopenVisible := showReopen || reopen.Focused()
			if reopenVisible {
				if hasSep {
					sepEl.Opacity(0).AccessHidden(true)
				}
				ageSlot.Opacity(0).AccessHidden(true)
			} else {
				reopen.Opacity(0)
			}
			reopen.Children(func() { agentResetIcon.standardView(c, sideTones.Section) })
			reopen.OnClick(func() { a.agentSetSessionSettled(sess.ID, false) })
			return
		}

		rowPadV, rowPadH := float32(4), float32(8)
		rowGap := float32(0)
		titleFontSize := m.FontSize
		metaFontSize := max(float32(11), m.FontSize-2)
		if phoneRoot {
			rowPadV, rowPadH = 9, 12
			rowGap = 3
			titleFontSize = max(15, m.FontSize+1.5)
			metaFontSize = max(12.5, m.FontSize-0.5)
			titleLineH = max(22, titleLineH+2)
			metaLineH = max(18, metaLineH+2)
		}
		btn = sessionButton().Height(sessRowH).Radius(sessRadius)
		if !a.useTouchUI(c) {
			btn.Drag(ref)
		}
		content = btn
		content.Column().FillWidth().Shrink(0).MinWidth(0).Padding(rowPadV, rowPadH, rowPadV, rowPadH).
			Gap(rowGap).AlignItems(ui.Start).Justify(ui.Center)
		var pinSlot ui.Element
		content.Children(func() {
			renderStatus := func() {
				if activelyRunning {
					startMs := max(sess.UpdatedAt, sess.CreatedAt)
					if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
						startMs = *sess.TurnStartedAt
					}
					var elapsed time.Duration
					if startMs > 0 {
						elapsed = max(0, c.Now().Sub(time.UnixMilli(startMs)))
					}
					goal := sess.Schedulers.Goal
					if sv := a.agent.sessions[sess.ID]; sv != nil && sv.goal != nil {
						goal = sv.goal
					}
					ui.Text(c, formatSidebarDuration(tx, elapsed)).
						FontSize(metaFontSize).FontWeight(500).FontFeatures("tnum").
						TextColor(statusColors.running).SingleLine().Shrink(0)
					if goal != nil && agentsvc.NormalizeThreadGoalStatus(goal.Status) == "active" {
						agentGoalIcon.standardView(c, statusColors.running).
							Label(tx.AgentGoalTitle()).Tooltip(tx.AgentGoalTitle()).Shrink(0)
					}
					ui.Box(c).Size(pinW, pinH).Center().Shrink(0).Children(func() {
						renderPixelOrbitSpinner(c, 11, t.Dark, sidebarStatusSpritePalette(statusColors.running), a.agentMotionDisabled(c))
					})
				} else if waitingBackground {
					// Match T3 Code Sidebar.logic.ts: background work awaiting completion renders
					// a non-pulsing muted Waiting badge (amber when output has stalled).
					waitColor := sideTones.Meta
					waitTip := tx.AgentBackgroundTasksRunning(sess.BackgroundTaskCount)
					if sess.BackgroundTaskStalledSinceMs > 0 {
						silentFor := max(time.Minute, c.Now().Sub(time.UnixMilli(sess.BackgroundTaskStalledSinceMs)))
						waitColor = statusColors.pending
						waitTip = tx.AgentBackgroundTaskStalledTooltip(formatSidebarDuration(tx, silentFor))
					}
					ui.Row(c.Key(keyPrefix + "bg-wait-" + sess.ID)).AlignItems(ui.Center).Gap(4).Shrink(0).Tooltip(waitTip).Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(waitColor).Shrink(0)
						ui.Text(c, tx.SidebarWaiting()).
							FontSize(metaFontSize).FontWeight(500).
							TextColor(waitColor).SingleLine().Shrink(0)
					})
				} else if statusLabel != "" {
					age := formatSidebarRelativeAge(tx, c.Now(), max(sess.UpdatedAt, sess.CreatedAt))
					ui.Text(c, statusLabel).
						FontSize(metaFontSize).FontWeight(500).TextColor(statusTone).
						SingleLine().Shrink(0).Tooltip(age)
				} else {
					tsMs := max(sess.UpdatedAt, sess.CreatedAt)
					if age := formatSidebarRelativeAge(tx, c.Now(), tsMs); age != "" {
						ui.Text(c, age).
							FontSize(metaFontSize).FontWeight(400).FontFeatures("tnum").
							TextColor(sideTones.Meta).SingleLine().Shrink(0)
					}
				}
			}

			titleRow := ui.Row(c.Key(keyPrefix + "title-" + sess.ID)).FillWidth().Height(titleLineH).
				AlignItems(ui.Center).Gap(6).MinWidth(0)
			if showAction {
				rightPad := float32(68)
				if hasPin {
					rightPad += pinW + 4
				}
				titleRow.Padding(0, rightPad, 0, 0)
			}
			titleRow.Children(func() {
				if statusTip != "" {
					ui.Box(c.Key(keyPrefix+"unread-"+sess.ID)).Size(6, 6).Radius(3).
						Background(statusTone).Label(statusTip).Tooltip(statusTip).Shrink(0)
				}
				ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
					lbl := ui.Text(c, title).FontSize(titleFontSize).FontWeight(titleWeight).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(labelColor)
					if sess.TitlePending {
						lbl.Opacity(0.55)
					}
				})
				statusSlot := ui.Row(c.Key(keyPrefix + "status-slot-" + sess.ID)).Height(titleLineH).
					Shrink(0).AlignItems(ui.Center).Justify(ui.End).Gap(4)
				statusSlot.Children(func() {
					if showAction {
						return
					}
					statusBadge := func() {
						ui.Row(c.Key(keyPrefix + "status-" + sess.ID)).Shrink(0).
							AlignItems(ui.Center).Gap(4).Justify(ui.End).Children(renderStatus)
					}
					if !activelyRunning {
						statusBadge()
					}
					if hasFork {
						forkTone := sideTones.Section
						if active || rowHovered {
							forkTone = sideTones.TitleRecede
						}
						ui.Box(c.Key(keyPrefix+"fork-"+sess.ID)).Size(pinW, pinH).Center().Shrink(0).Children(func() {
							agentForkIcon.standardView(c, forkTone)
						})
					}
					if hasPin {
						pinSlot = ui.Box(c).Size(pinW, pinH).Shrink(0)
					} else if phoneRoot {
						renderAgentDisclosureChevron(c, 12, 0.72, 0, sideTones.Meta.Alpha(0.55))
					}
					if activelyRunning {
						statusBadge()
					}
				})
			})

			meta := ui.Row(c.Key(keyPrefix+"meta-"+sess.ID)).FillWidth().Height(metaLineH).
				Margin(1, 0, 0, 0).AlignItems(ui.Center).Gap(5).MinWidth(0)
			meta.Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(5).Children(func() {
					monogram(monogramSize, monogramRadius, func() float32 {
						if phoneRoot {
							return 8.5
						}
						return 7.5
					}())
					ui.Text(c, projText).FontSize(metaFontSize).FontWeight(400).
						TextColor(sideTones.Meta).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).
						Translate(0, -0.75)
					if branch != "" {
						ui.Text(c, "·").FontSize(metaFontSize).FontWeight(400).
							TextColor(sideTones.Meta.Alpha(0.7)).SingleLine().Shrink(0).
							Translate(0, -0.75)
						ui.Text(c, branch).FontSize(metaFontSize).FontWeight(400).TextColor(sideTones.Meta).
							SingleLine().Ellipsis("…").Shrink(2).MinWidth(0).
							Translate(0, -0.75)
					}
				})
				if pendingCount > 0 {
					badge := tx.AgentSidebarPendingBadge(pendingCount)
					ui.Row(c.Key(keyPrefix+"pending-"+sess.ID)).
						Padding(1, 5).Radius(99).Gap(3).AlignItems(ui.Center).Shrink(0).
						Background(statusColors.pendingBackground).Border(0.5, statusColors.pending.Alpha(0.26)).
						Tooltip(badge).Children(func() {
						renderPixelPendingBeacon(c, 9, t.Dark, sidebarStatusSpritePalette(statusColors.pending))
						ui.Text(c, badge).FontSize(max(10, m.FontSize-3)).FontWeight(500).FontFeatures("tnum").
							TextColor(statusColors.pending).SingleLine()
					})
				}
				if hostLabel != "" {
					displayHost := displayHostLabel(hostLabel)
					hostMaxW := float32(128)
					if pendingCount > 0 {
						hostMaxW = 76
					}
					ui.Row(c).Shrink(0).MaxWidth(hostMaxW).AlignItems(ui.Center).Gap(2).
						Tooltip(tx.SidebarMachineScope(hostLabel)).Children(func() {
						sidebarMachineIcon.standardView(c, sideTones.Meta).Shrink(0).
							Label(tx.SidebarMachineScope(hostLabel)).Translate(0, 0.25)
						ui.Text(c, displayHost).FontSize(metaFontSize).FontWeight(400).
							TextColor(sideTones.Meta).SingleLine().Ellipsis("…").MinWidth(0).
							Translate(0, -0.75)
					})
				}
				brandCol := sidebarEngineBrandColor(effEngine, t.Dark, sideTones.Meta, active || rowHovered, false)
				ui.Box(c).Size(pinW, metaLineH).Center().Shrink(0).Children(func() {
					engineBrandIcon(effEngine).drawView(c, 13.5, brandCol, 0, false).
						Label(engineLabel).Tooltip(engineLabel).Translate(0, 0.25)
				})
			})
		})
		if glass {
			row.Border(selectionRimWidth(t.Dark), ui.Color{})
		}
		styleSidebarRowSurface(row, btn.Pressed())

		if hasPin {
			pb := ui.ButtonBase(c.Key(keyPrefix+"pin-"+sess.ID)).Size(pinW, pinH).Radius(4).Center().
				Label(tx.AgentUnpinSession()).Tooltip(tx.AgentUnpinSession())
			if activelyRunning {
				// Keep the pin accessible as a separate button while the slot sets its position.
				pb.AttachTo(pinSlot, ui.AnchorCenter, ui.AnchorCenter).AttachEdgeMargin(0)
			} else {
				pb.Absolute().Right(rowPadH).Top(rowPadV + (titleLineH-pinH)/2)
			}
			if pb.Pressed() {
				pb.Background(p.Pressed)
			} else if pb.Hovered() {
				pb.Background(p.Hover)
			}
			pinIcon := agentPinIcon
			pinTone := sideTones.Section
			if active || rowHovered {
				pinTone = sideTones.TitleRecede
			}
			if pb.Hovered() || pb.Pressed() {
				pinIcon = agentPinSlashIcon
				pinTone = p.Text
			}
			pb.Children(func() { pinIcon.standardView(c, pinTone) })
			pb.OnClick(func() { a.agentSetSessionPinned(sess.ID, false) })
		}

		if showAction {
			actionRight := rowPadH
			if hasPin {
				actionRight += pinW + 4
			}
			action := ui.ButtonBase(c.Key(keyPrefix+"settle-"+sess.ID)).
				Absolute().Right(actionRight).Top(rowPadV).Height(titleLineH).Padding(0, 5).Radius(5).Gap(3).
				AlignItems(ui.Center).Justify(ui.Center).Label(actionLabel)
			if action.Pressed() {
				action.Background(p.Pressed)
			} else if action.Hovered() {
				action.Background(p.Hover)
			}
			tone := sideTones.Section
			if action.Hovered() || action.Pressed() {
				tone = p.Text
			}
			action.Children(func() {
				actionIcon.standardView(c, tone).Shrink(0)
				ui.Text(c, actionLabel).FontSize(max(11, m.FontSize-2)).FontWeight(400).
					TextColor(tone).SingleLine().Shrink(0)
			})
			action.OnClick(func() { a.agentToggleSessionSettled(sess.ID) })
		}
	})
		return row
	}

	if a.useTouchUI(c) {
		a.mobileSwipeRowWrap(c, t, p, tx, mobileSwipeRowSpec{
			rowKey:      keyPrefix + sess.ID,
			sess:        sess,
			turnRunning: turnRunning,
			sessRowH:    sessRowH,
			sessRadius:  sessRadius,
			actionLabel: actionLabel,
			actionIcon:  actionIcon,
		}, func(_ ui.Element, fgBacking ui.Color, suppressClick func() bool) ui.Element {
			return buildSessionRow(fgBacking, suppressClick)
		})
		return
	}
	buildSessionRow(ui.Color{}, nil)
}

func (a *app) renderAgentChatBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool, paneW float32) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	pv := a.agent.ensurePaneView(blk.ID)
	a.agentScheduleAudioPlaybackRefresh(c, a.agentMotionDisabled(c))

	root := ui.Column(c.Key("chat-root-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
	root.Draw(func(_ *ui.Painter, r ui.Rect) {
		pv.chatPaneBounds = r
	})

	root.Children(func() {
		if fadeContent {
			defer a.renderInactivePaneFadeScrim(c, t, p)
		}
		defer a.renderResidentThreadDetailsOverlay(c, t, p, m, tx, blk, pv, paneW)
		a.reconcilePaneProjectPicker(blk)
		sess, ok := a.agentFindSession(blk.SessionID)
		var sv *agentSessionView
		if (blk.SessionID == "" || !ok) && isDraftSideChatBlock(blk) {
			if draftSess, hasDraft := a.draftSideChatPreviewSession(blk, pv); hasDraft {
				sess = draftSess
				if pv.creatingSession && pv.creatingSessionView != nil {
					sess.Status = "running"
					sv = pv.creatingSessionView
				} else {
					sv = &agentSessionView{hydrated: true}
				}
				ok = true
			}
		} else if (blk.SessionID == "" || !ok) && pv.creatingSession && pv.creatingSessionView != nil {
			if proj, hasProj := a.agentFindProject(pv.creatingProjectID); hasProj {
				sess = agentsvc.Session{
					ProjectID: proj.ID,
					UserSelection: agentsvc.ExecutionProfile{
						ID:     agentsvc.ProfileSlotInherit,
						Model:  pv.creatingModel,
						Effort: pv.creatingEffort,
					},
					RuntimeMode: pv.creatingSandbox,
					Status:      "running",
				}
				sv = pv.creatingSessionView
				ok = true
			}
		}
		if !ok {
			if len(a.agentUserProjects()) == 0 {
				a.renderAgentEmptyPane(c, t, tones, p, m, tx, blk, pv)
				return
			}
			if proj, hasProj := a.agentPaneProject(blk); hasProj {
				a.renderAgentNewSessionPane(c, t, p, tones, m, tx, blk, pv, proj, agentsvc.Session{}, false, paneW)
				return
			}
			a.renderAgentEmptyPane(c, t, tones, p, m, tx, blk, pv)
			return
		}

		if sv == nil {
			sv = a.agent.ensureSessionView(sess.ID)
		}
		a.ensurePaneComposerDraftRestored(blk, pv, "")
		if sess.IsHiddenChild() {
			a.renderAgentCompanionTabStrip(c, t, p, tones, tx, blk, sess)
		}
		if sess.ID != "" && !sv.hydrated && !sv.attachInFlight && a.isInlineTestGateway() {
			ownerSID, _ := splitServerEntityID(sess.ID)
			var hyd agentsvc.HydrateResult
			if _, err := a.callAgentRPC(context.Background(), ownerSID, "agent.session.attach", map[string]any{
				"session_id": sess.ID,
				"hydrate":    true,
			}, &hyd); err == nil {
				a.applyAgentHydrateResult(hyd)
			}
		}
		proj, _ := a.agentFindProject(sess.ProjectID)
		hasMobileOutbox := len(a.mobileOutboxEntriesForSession(sess.ID)) > 0
		if !sess.IsHiddenChild() && strings.TrimSpace(sess.ActiveNativeThreadID()) == "" && len(sv.items) == 0 && len(sv.queuedTurns) == 0 && !hasMobileOutbox && sess.MessageCount == 0 && sv.turnError == "" && sv.retryNotice == "" && !sv.truncated && sess.Status != "running" && a.agentWorktreeSetupSnapshot(sess.ID) == nil {
			pv.lastSessionID = sess.ID
			pv.lastContentSeq = sv.contentSeq
			a.renderAgentNewSessionPane(c, t, p, tones, m, tx, blk, pv, proj, sess, true, paneW)
			return
		}

		// Maintain Smart Scroll-Lock before attaching TrackScroll to the timeline container.
		// Unpin on any upward scroll (> 1pt) without touching idle scroll state so mouse-wheel
		// glides and fine trackpad swipes aren't cancelled at frame 0, and pause bottom-follow
		// across disclosure toggles so clicked headers stay stationary while expanding downward.
		sessionChanged := pv.lastSessionID != sess.ID
		if sessionChanged {
			a.closeInlineMarkdownVideo()
			pv.lastDisclosureSeq = sv.disclosureExpandSeq
			pv.holdScrollFrames = 0
			clearAgentDisclosureAnchor(pv)
			pv.pendingChipLabel = ""
			pv.pendingChipError = false
			pv.hasChatSelection = false
			pv.scrollMoving = false
			pv.lastRenderedScrollY = pv.scroll.Y
			clear(pv.turnHeights)
			clear(pv.turnHeightSegCounts)
		} else if pv.lastDisclosureSeq != sv.disclosureExpandSeq {
			pv.lastDisclosureSeq = sv.disclosureExpandSeq
			pv.pinnedBottom = false
			// Keep the clicked header stationary for about half a second when the
			// disclosure animates. Motion Off is instant, so two frames are enough
			// to settle without blocking the pinned bottom.
			if a.agentMotionDisabled(c) {
				pv.holdScrollFrames = 2
			} else {
				pv.holdScrollFrames = 30
			}
		}
		if pv != nil && !sessionChanged {
			pv.scrollMoving = pv.scroll.Active() || math.Abs(float64(pv.scroll.Y-pv.lastRenderedScrollY)) > 0.5
		}

		prevMaxY := pv.lastMaxY
		holdingDisclosure := pv.holdScrollFrames > 0
		pendingRyugiReveal := a.hasPendingInlineRyugiReveal(blk.ID, sess.ID)
		if holdingDisclosure && a.agentMotionDisabled(c) {
			c.After(time.Millisecond)
		}
		maxYGrewWhilePinned := !holdingDisclosure && !pendingRyugiReveal && pv.pinnedBottom && pv.scroll.MaxY > prevMaxY && pv.scroll.Y >= prevMaxY-1 && pv.scroll.Y < pv.scroll.MaxY-1
		if !sessionChanged && !pv.scroll.Scrolling() && !maxYGrewWhilePinned && !holdingDisclosure && !pendingRyugiReveal {
			if pv.scroll.MaxY <= 1 {
				pv.pinnedBottom = true
			} else {
				distFromBottom := pv.scroll.MaxY - pv.scroll.Y
				if pv.pinnedBottom && distFromBottom > 1 {
					pv.pinnedBottom = false
				} else if !pv.pinnedBottom && distFromBottom <= 1 {
					pv.pinnedBottom = true
				}
			}
		}
		followBottom := sessionChanged || pv.lastContentSeq != sv.contentSeq || maxYGrewWhilePinned
		if pv.pinnedBottom && !pv.scroll.Active() && followBottom && !holdingDisclosure && !pendingRyugiReveal {
			pv.scroll.Y = math.MaxFloat32
		}
		pv.disclosureAnimating = false
		pv.streamingActive = sess.Status == "running" || sv.status == "running"
		activeWin := a.ensureLayout().activeWindow()
		a.observeMobileStreamHaptics(c, sess.ID, sv, activeWin != nil && activeWin.FocusedBlockID == blk.ID)

		colMaxW := a.agentChatColumnMaxWidth(paneW)
		fontSz, lineHt, touchMode := a.contentFontSize(), a.proseLineHeight(), usesTouchControls(c)
		if !a.isDesktopPlatform() {
			touchMode = true
		}
		if math.Abs(float64(colMaxW-pv.turnHeightsW)) > 0.5 ||
			pv.turnHeightsFontSize != fontSz ||
			pv.turnHeightsLineHeight != lineHt ||
			pv.turnHeightsTouch != touchMode {
			clear(pv.turnHeights)
			clear(pv.turnHeightSegCounts)
			pv.turnHeightsW = colMaxW
			pv.turnHeightsFontSize = fontSz
			pv.turnHeightsLineHeight = lineHt
			pv.turnHeightsTouch = touchMode
		}
		sidePad := float32(16)
		lane := a.resolveAgentChatLane(c, blk, pv, paneW, sidePad, colMaxW)
		if sess.Lineage.ForkedFromID != "" {
			// The fork origin stays pinned above the transcript so it remains
			// visible when the inherited history opens scrolled to the bottom.
			ui.Row(c.Key("chat-fork-context-wrap-"+blk.ID)).FillWidth().Justify(ui.Center).
				Padding(8, sidePad+lane.InsetEnd, 2, sidePad+lane.InsetStart).Children(func() {
				ui.Box(c.Key("chat-fork-context-col-" + blk.ID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).Children(func() {
					a.renderAgentForkContextBanner(c, p, tones, tx, blk, sess)
				})
			})
		}
		if orc := a.effectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
			ui.Row(c.Key("chat-orc-strip-wrap-"+blk.ID)).FillWidth().Justify(ui.Center).
				Padding(8, sidePad+lane.InsetEnd, 2, sidePad+lane.InsetStart).Children(func() {
				ui.Box(c.Key("chat-orc-strip-col-" + blk.ID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).Children(func() {
					a.renderAgentOrchestratorTopStrip(c, p, tones, tx, blk, sv, sess, orc)
				})
			})
		}
		timelineWrap := ui.Box(c.Key("chat-timeline-wrap-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
		if pv != nil {
			pv.chatViewportBounds = timelineWrap.Bounds()
			clear(pv.citationMessageIDs)
			clear(pv.citationMessageElementIDs)
			clear(pv.itemBounds)
			if pv.scroll.Scrolling() {
				a.clearCitationSelectionFor(pv)
			}
			if a.useTouchUI(c) && pv.composerFocused {
				for _, touch := range timelineWrap.Touches() {
					dx := touch.X - touch.StartX
					dy := touch.Y - touch.StartY
					absDX := max(dx, -dx)
					if dy > 36 && dy > 1.5*absDX {
						pv.touchFocusTracked = false
						a.blurFocusedInputs(c)
						break
					}
				}
			}
		}
		timelineWrap.Children(func() {
			scroll := ui.Scroll(c.Key("chat-scroll-" + blk.ID)).Fill().TrackScroll(&pv.scroll)
			// Avoid scroll.Masks(...) on the full-pane chat scroll viewport:
			// multi-layer masks allocate a ~16MB RGBA bitmap per frame and force
			// every rounded message/tool card off GPU analytic clipping into CPU
			// ClipMask rasterization. Feather the lip above the floating composer
			// with a lightweight IgnoreInput gradient scrim overlay instead.
			if pv != nil {
				if a.useTouchUI(c) && pv.composerFocused {
					if !pv.touchFocusTracked {
						pv.touchFocusAnchorY = pv.scroll.Y
						pv.touchFocusTracked = true
					} else if pv.scroll.Scrolling() {
						pv.touchFocusAnchorY = pv.scroll.Y
					} else if pv.pinnedBottom || pv.scroll.MaxY < prevMaxY-0.5 {
						// Shrinking the composer (e.g. deleting draft lines or collapsing
						// the queue deck) reduces scroll.MaxY and clamps scroll.Y downward.
						// Re-anchor instead of treating that layout clamp as a scroll-up blur.
						pv.touchFocusAnchorY = pv.scroll.Y
					} else if pv.scroll.Y > pv.touchFocusAnchorY {
						pv.touchFocusAnchorY = pv.scroll.Y
					} else if pv.scroll.Y < pv.touchFocusAnchorY-24 {
						pv.touchFocusTracked = false
						a.blurFocusedInputs(c)
					}
				} else {
					pv.touchFocusTracked = false
				}
			}
			scroll.Draw(func(_ *ui.Painter, r ui.Rect) {
				cc, sc := c, &pv.scroll
				viewportShrank := pv.lastViewportH > 0 && r.H > 0 && r.H < pv.lastViewportH-1
				if r.H > 0 {
					pv.lastViewportH = r.H
				}
				pv.lastMaxY = sc.MaxY
				if pv.prependAnchor {
					if !sc.Active() {
						delta := sc.MaxY - pv.prependAnchorMaxY
						pv.prependAnchor = false
						if delta > 0 {
							sc.Y = max(0, min(pv.prependAnchorY+delta, sc.MaxY))
							cc.Invalidate()
						}
					}
				} else if !sessionChanged && !sc.Active() && sc.MaxY > 0 && prevMaxY > 0 &&
					sc.Y <= 0.5 && !pv.pinnedBottom && sv.truncated && !sv.olderBusy && !sv.olderError &&
					!sv.olderAutoDeferred() && !a.agentOlderUnsupported(sess.ID, sv) {
					// Scrolling to the top of a budget-truncated timeline pages the
					// next older turns in automatically.
					a.agentLoadOlderSession(sess.ID)
				}
				if pv.pinnedBottom && !sc.Active() && !holdingDisclosure && !pv.hasChatSelection && ((sc.MaxY > sc.Y+0.5) || (viewportShrank && sc.MaxY > 0)) {
					sc.Y = sc.MaxY
					pv.lastMaxY = sc.MaxY
					cc.Invalidate()
				} else if !sc.Active() && sc.Y > sc.MaxY+0.5 {
					// When the keyboard dismisses or composer shrinks, viewport height grows
					// and sc.MaxY drops; clamp sc.Y so no empty void lingers below the last turn.
					sc.Y = max(0, sc.MaxY)
					pv.lastMaxY = sc.MaxY
					cc.Invalidate()
				}
			})
			scroll.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
				applyAgentDisclosureScrollAnchor(c, pv)
			})
			effComposerH := pv.composerH
			if !a.viewport.DockedComposer && effComposerH <= 0 {
				effComposerH = 112
			}
			scroll.Children(func() {
				bottomPad := 24 + effComposerH
				if a.viewport.DockedComposer {
					if a.viewport.IsShort() && a.viewport.KeyboardOpen {
						bottomPad = 8
					} else if a.viewport.KeyboardOpen {
						bottomPad = 14
					} else {
						bottomPad = 20
					}
					bottomPad += a.mobileFloatingBottomClearance(c, tx, pv, sv, sess.ID)
				}
				ui.Row(c).FillWidth().Justify(ui.Center).Padding(18, sidePad+lane.InsetEnd, bottomPad, sidePad+lane.InsetStart).Children(func() {
					chatCol := ui.Column(c.Key("chat-col-" + blk.ID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).Gap(14).Selectable()
					if pv != nil {
						chatCol.Bind(&pv.chatColHandle)
						pv.chatColID = chatCol.ID()
						a.attachCitationSelection(c, blk, pv, sess.ID, chatCol)
					}
					chatCol.Children(func() {
						surf := a.agentSurfaces(t, p)

						if sess.IsSubagent() && len(sv.items) > 0 {
							a.renderAgentSubagentContextBanner(c, p, tones, tx, blk, sess)
						} else if sess.IsSideChat() && len(sv.items) > 0 {
							a.renderAgentSideChatContextBanner(c, p, tones, tx, blk, sess)
						}
						if sv.truncated {
							a.renderAgentHistoryEarlierControl(c, sess.ID, sv, tones, p, tx)
						}
						wtSetupSnap := a.agentWorktreeSetupSnapshot(sess.ID)
						if wtSetupSnap != nil {
							a.renderWorktreeSetupCard(c, t, p, tones, surf, tx, blk, pv, sess, wtSetupSnap)
						}
						if wtSetupSnap == nil && len(sv.items) == 0 && sv.turnError == "" && sv.retryNotice == "" && !sv.truncated && !hasMobileOutbox {
							if sv.hydrating && !sv.hydrated {
								a.renderAgentSessionLoading(c, p, tones, tx, sess.ID, sv)
							} else {
								emptyLabel := tx.AgentEmptySessionReady()
								if sess.IsSubagent() {
									emptyLabel = tx.AgentSubagentRunsOnItsOwn()
								} else if sess.IsSideChat() {
									emptyLabel = tx.AgentSideChatEmpty()
								}
								ui.Column(c.Key("chat-session-empty-"+sess.ID)).FillWidth().Padding(48, 16, 24, 16).Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Box(c).Size(36, 36).Radius(10).Center().
										Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
										if sess.IsSubagent() {
											agentSubagentProviderIcon(sess.UserSelection.Model, sess.EffectiveEngine()).drawView(c, 18, tones.Secondary, 0, false)
										} else if sess.IsSideChat() {
											agentSideChatIcon.standardView(c, tones.Secondary)
										} else {
											renderPixelPlanetBadge(c, 20, t.Dark, p)
										}
									})
									ui.Text(c, emptyLabel).FontSize(13.5).TextColor(tones.Secondary).TextAlign(ui.Center)
								})
							}
						} else if len(sv.items) == 0 && sv.turnError == "" && sv.retryNotice == "" && !hasMobileOutbox {
							ui.Text(c, tx.AgentEmptySessionReady()).FontSize(13).TextColor(tones.Secondary)
						}

						lastAssistantInterrupted := false
						if pv.seenAnswered == nil {
							pv.seenAnswered = make(map[string]bool, 8)
						} else {
							clear(pv.seenAnswered)
						}
						seenAnswered := pv.seenAnswered
						effectiveActiveTurnID := sv.activeTurnID
						if effectiveActiveTurnID == "" && (sess.Status == "running" || sv.status == "running") && len(sv.items) > 0 {
							if last := sv.items[len(sv.items)-1]; last != nil && last.Kind == "user" && last.Phase != "steer" && last.optimistic {
								effectiveActiveTurnID = "__pending_turn__"
							}
						}
						displayTurns := sv.cachedDisplayTurnsFor(effectiveActiveTurnID, sess.ResourceProtection)
						a.reconcileInlineRyugiChoice(blk.ID, sv)
						if len(displayTurns) > 0 {
							if pv.seenTurnKeys == nil {
								pv.seenTurnKeys = make(map[string]int, len(displayTurns))
							} else {
								clear(pv.seenTurnKeys)
							}
							if pv.seenTraceKeys == nil {
								pv.seenTraceKeys = make(map[string]int, len(displayTurns))
							} else {
								clear(pv.seenTraceKeys)
							}
							seenTurnKeys := pv.seenTurnKeys
							seenTraceKeys := pv.seenTraceKeys
							segIdx := 0
							viewH := pv.chatViewportBounds.H
							if viewH <= 0 {
								viewH = 900
							}
							compactTimeline := !a.isDesktopPlatform() || a.viewport.IsCompact()
							overscan := max(float32(480), viewH*0.55)
							collapseMinTurns := 8
							keepEdges := 2
							if compactTimeline {
								overscan = max(float32(420), viewH*0.65)
								collapseMinTurns = 6
								keepEdges = 1
							}
							effectiveScrollY := pv.scroll.Y
							if effectiveScrollY > pv.lastMaxY {
								effectiveScrollY = pv.lastMaxY
							}
							bandTop := effectiveScrollY - overscan
							bandBot := effectiveScrollY + viewH + overscan
							canCollapseOffscreen := len(displayTurns) > collapseMinTurns &&
								pv.lastMaxY > 0 &&
								!pv.hasChatSelection &&
								pv.citationPendingReveal == nil &&
								pv.citationHighlight.MessageID == "" &&
								!pendingRyugiReveal &&
								!pv.prependAnchor &&
								!sessionChanged
							estY := float32(18)
							estYValid := true
							computeMinimap := pv != nil && !a.useTouchUI(c)
							if pv != nil {
								pv.turnMinimapY = pv.turnMinimapY[:0]
								pv.turnMinimapLabels = sv.cachedTurnLabels
							}
							turnsKey := "chat-turns-" + blk.ID
							if sv.renderEpoch > 0 {
								turnsKey += "-" + strconv.FormatUint(sv.renderEpoch, 10)
							}
							ui.Column(c.Key(turnsKey)).FillWidth().MinWidth(0).Gap(26).Children(func() {
								for turnIdx, turn := range displayTurns {
									turnGroupKey := agentDisplayTurnKey(turn, turnIdx)
									if count := seenTurnKeys[turnGroupKey]; count > 0 {
										seenTurnKeys[turnGroupKey] = count + 1
										turnGroupKey = turnGroupKey + "-" + strconv.Itoa(count)
									} else {
										seenTurnKeys[turnGroupKey] = 1
									}
									if computeMinimap {
										turnY := estY
										if !estYValid {
											turnY = float32(turnIdx) * 180
										}
										pv.turnMinimapY = append(pv.turnMinimapY, turnY)
									}
									isLatestTurn := turnIdx == len(displayTurns)-1
									if canCollapseOffscreen && estYValid && turnIdx >= keepEdges && turnIdx < len(displayTurns)-keepEdges {
										if cachedH := pv.turnHeights[turnGroupKey]; cachedH > 0 &&
											pv.turnHeightSegCounts[turnGroupKey] == len(turn) &&
											agentDisplayTurnSettled(sv, turn) &&
											(estY+cachedH < bandTop || estY > bandBot) {
											ui.Box(c.Key("turn-grp-" + turnGroupKey)).FillWidth().Height(cachedH).Shrink(0)
											agentAdvanceCollapsedTurnBookkeeping(sv, turn, seenTraceKeys, &segIdx, seenAnswered)
											estY += cachedH + 26
											continue
										}
									}
									rawTerminalAnswerKey := agentTerminalAnswerKey(turn)
									latestTurnActive := isLatestTurn && (sess.HasActiveWork() || (sv.status == "running" && (sv.activeTurnID == "" || agentTurnContainsID(turn, sv.activeTurnID))))
									terminalAnswerKey := rawTerminalAnswerKey
									if latestTurnActive {
										terminalAnswerKey = ""
									}
									latestTurnHasCompletedAnswer := false
									if latestTurnActive {
										for _, s := range turn {
											if s.answerItem != nil && s.answerItem.Completed && s.answerItem.Status != "running" {
												latestTurnHasCompletedAnswer = true
												break
											}
										}
									}
									turnCol := ui.Column(c.Key("turn-grp-" + turnGroupKey)).FillWidth().MinWidth(0).Gap(10)
									if latestTurnActive && !latestTurnHasCompletedAnswer && len(displayTurns) >= 2 && !a.viewport.DockedComposer && pv != nil {
										vh := pv.chatViewportBounds.H
										if vh <= 0 {
											vh = pv.lastViewportH
										}
										if stageH := vh - bottomPad - 170; stageH > 140 {
											turnCol.MinHeight(stageH)
										}
									}
									turnHovered := !pv.scrollMoving && turnCol.Hovered()
									turnCol.Children(func() {
										var seenOmittedTurns map[string]bool
										for _, seg := range turn {
											curIdx := segIdx
											segIdx++
											if seg.userItem != nil {
												if !isInternalSchedulerHandoffPrompt(seg.userItem.Text) {
													userKey := agentItemKey(seg.userItem)
													if seg.userItem.FreshContext {
														a.renderAgentFreshSessionDivider(c, tones, tx, "fresh-ctx-"+userKey)
													}
													// Sent time, worked time, copy and rollback sit on their own
													// line under the bubble, right-aligned to its trailing edge.
													ui.Column(c.Key("user-turn-" + userKey)).FillWidth().MinWidth(0).
														AlignItems(ui.End).Gap(2).ZIndex(2).PassThrough().Children(func() {
														if strings.TrimSpace(seg.userItem.ScheduledTaskID) != "" {
															a.renderAgentScheduledPromptCard(c, tones, p, tx, sv, blk.ID, sess.ID, proj.RootPath, seg.userItem, paneW)
														} else {
															a.renderAgentUserBubbleBox(c, tones, p, tx, sv, blk.ID, proj.RootPath, seg.userItem, paneW)
														}
														if seg.userItem.DetailTruncated {
															a.renderAgentItemPullStatus(c, t, p, tones, tx, sess.ID, sv, seg.userItem, "user-pull-"+userKey)
														}
														a.renderAgentUserMetaRow(c, tones, p, tx, blk.ID, seg.userItem, sv, turnHovered)
													})
												} else if seg.turnID != "" && len(sv.turnOmitted) > 0 && !seenOmittedTurns[seg.turnID] {
													if seenOmittedTurns == nil {
														seenOmittedTurns = make(map[string]bool, 4)
													}
													seenOmittedTurns[seg.turnID] = true
													if om := sv.turnOmitted[seg.turnID]; om != nil && om.Count > 0 {
														a.renderAgentTurnOmittedControl(c, sess.ID, seg.turnID, om, sv, tones, p, tx)
													}
												}
												continue
											}
											if seg.turnID != "" && len(sv.turnOmitted) > 0 && !seenOmittedTurns[seg.turnID] {
												if seenOmittedTurns == nil {
													seenOmittedTurns = make(map[string]bool, 4)
												}
												seenOmittedTurns[seg.turnID] = true
												if om := sv.turnOmitted[seg.turnID]; om != nil && om.Count > 0 {
													a.renderAgentTurnOmittedControl(c, sess.ID, seg.turnID, om, sv, tones, p, tx)
												}
											}
											if seg.compactionItem != nil {
												a.renderAgentCompactionNotice(c, t, p, tones, tx, pv, seg.compactionItem)
												continue
											}
											traceKey := agentAllocateTraceKey(seg, curIdx, seenTraceKeys)
											traceInfo := sv.cachedTraceSummaryFor(traceKey, seg, effectiveActiveTurnID)
											if traceInfo.anyTraceRunning {
												pv.streamingActive = true
											}
											answerReady := agentSegmentAnswerReady(seg.answerItem)
											if !traceInfo.show && !answerReady {
												if seg.answerItem != nil {
													pv.streamingActive = true
												} else {
													a.recordAgentTurnSkippedDiag(sess.ID, sv, seg, curIdx)
												}
												continue
											}
											replyGap := float32(7)
											if traceInfo.show && (sv.expandedThoughts[traceKey] || sv.workedFor[traceKey]) && traceInfo.hasExpandableSteps {
												replyGap = 10
											}
											ui.Column(c.Key("turn-reply-" + traceKey)).FillWidth().MinWidth(0).Gap(replyGap).PassThrough().Children(func() {
												if traceInfo.show {
													a.renderAgentTurnTrace(c, t, p, tones, tx, pv, blk.ID, sess.ID, sv, proj.RootPath, traceKey, seg, traceInfo)
												}
												if answerReady {
													lastAssistantInterrupted = seg.answerItem.Status == "interrupted"
													ansKey := agentItemKey(seg.answerItem)
													terminalAnswer := terminalAnswerKey != "" && ansKey == terminalAnswerKey
													reserveFooter := terminalAnswer || (rawTerminalAnswerKey != "" && ansKey == rawTerminalAnswerKey)
													a.renderAgentAssistantItem(c, t, p, tones, tx, pv, blk.ID, sv, proj.RootPath, seg.answerItem, turnHovered, isLatestTurn, terminalAnswer, reserveFooter)
												} else if seg.answerItem != nil {
													pv.streamingActive = true
												}
												a.renderAgentAnsweredUserInputs(c, p, tones, tx, sv, seg.turnID, seenAnswered)
											})
										}
										if len(turn) > 0 && turn[0].turnID != "" && len(sv.turnOmitted) > 0 && !seenOmittedTurns[turn[0].turnID] {
											if om := sv.turnOmitted[turn[0].turnID]; om != nil && om.Count > 0 {
												a.renderAgentTurnOmittedControl(c, sess.ID, turn[0].turnID, om, sv, tones, p, tx)
											}
										}
									})
									bH := turnCol.LayoutBounds().H
									if bH <= 0 {
										bH = turnCol.Bounds().H
									}
									if bH > 0 {
										if pv.turnHeights == nil {
											pv.turnHeights = make(map[string]float32, len(displayTurns))
											pv.turnHeightSegCounts = make(map[string]int, len(displayTurns))
										}
										pv.turnHeights[turnGroupKey] = bH
										pv.turnHeightSegCounts[turnGroupKey] = len(turn)
										estY += bH + 26
									} else if prevH := pv.turnHeights[turnGroupKey]; prevH > 0 {
										estY += prevH + 26
									} else {
										estYValid = false
									}
								}
							})
						}

						a.renderAgentAnsweredUserInputs(c, p, tones, tx, sv, "", seenAnswered)
						a.renderMobileOutboxItems(c, t, p, tones, tx, blk, sess.ID)

						// Session notices belong to the latest turn, so they sit at the
						// end of the transcript, next to the turn error banner, instead
						// of at the top where an active reader never sees them.
						a.renderAgentSessionNoticesBar(c, p, tones, surf, tx, sv, sess)
						a.renderAgentSideChatWaitingBanner(c, p, tx, blk, sess)

						if sv.interrupted && !lastAssistantInterrupted {
							renderAgentSystemNotice(c, "turn-interrupted-"+sess.ID, tx.AgentTurnInterrupted(), tones)
						}
						if sv.retryNotice != "" && sv.turnError == "" {
							renderAgentSystemNotice(c, "turn-retry-"+sess.ID, formatAgentReconnectNotice(tx, sv), tones)
						}
						if sv.turnError != "" {
							a.renderAgentTurnErrorBanner(c, tones, p, tx, blk, sess.ID, sv)
						}
						a.renderAgentClaudePoolCooldownBanner(c, tones, p, tx, blk, pv, sv)
					})
				})
			})
			if a.viewport.DockedComposer {
				a.renderMobileTopScrollEdge(c, "chat-top-edge-"+blk.ID, p.Canvas, 18)
			}
			// Only write MaxFloat32 when content/session actually changed (followBottom);
			// mutating Y on unchanged frames cancels s.wheel at T0 of a mouse-wheel notch,
			// while scroll.Draw catches intermediate word-reveal line wraps cleanly.
			if pv.pinnedBottom && !pv.scroll.Active() && !holdingDisclosure && followBottom {
				pv.scroll.Y = math.MaxFloat32
			}
			// Never let automatic animations steal bottom-follow when pinnedBottom is
			// true; holdScrollFrames is strictly for keeping scrolled-up or clicked
			// disclosures stationary.
			if pv.disclosureAnimating && !pv.pinnedBottom {
				if pv.holdScrollFrames < 1 {
					pv.holdScrollFrames = 1
				}
			} else if pv.holdScrollFrames > 0 {
				pv.holdScrollFrames--
			}
			pv.lastMaxY = pv.scroll.MaxY
			pv.lastRenderedScrollY = pv.scroll.Y
			pv.lastSessionID = sess.ID
			pv.lastContentSeq = sv.contentSeq

			showJump := !pv.pinnedBottom && !holdingDisclosure && pv.scroll.MaxY > 40 && (pv.scroll.MaxY-pv.scroll.Y) > 70
			pendingLabel := a.agentPendingOverlayLabel(c, tx, pv, sess.ID)
			noticeText := ""
			if pendingLabel == "" {
				noticeText = a.agentActionNoticeActive(c, sess.ID)
			}
			if a.viewport.DockedComposer {
				a.renderMobileFloatingStatusCluster(
					c, t, p, tones, tx, blk, pv, sv, sess.ID, timelineWrap, lane, colMaxW,
					showJump, pendingLabel, noticeText,
					func() { a.agentInterruptTurn(sess.ID) },
				)
			} else {
				jumpProg := a.agentProgress(timelineWrap, "jump-pill", showJump, c)
				jumpSize := workspaceControlSize(c, 32)
				if showJump || jumpProg > 0.01 {
					disableMotion := a.pillMotionDisabled(c)
					jumpBottom := effComposerH + 16
					liveStreamPill := pv.streamingActive
					pillH := jumpSize
					jp := ui.ButtonBase(c.Key("jump-latest-"+blk.ID)).
						Absolute().Bottom(jumpBottom).ZIndex(10).
						Center().
						TranslatePercent(-50, 0).Translate(0, (1-jumpProg)*16).
						Opacity(jumpProg).IgnoreInput(!showJump).
						Label(tx.AgentJumpToLatest())
					if lane.InsetEnd > 0 && lane.Width > 0 {
						jp.Left(lane.Left + lane.Width/2)
					} else {
						jp.LeftPercent(50)
					}
					jp.KeepFocus()
					if liveStreamPill {
						jp.Height(pillH).MinWidth(pillH).Padding(0, 13).Radius(pillH / 2).Gap(7)
					} else {
						jp.Size(jumpSize, jumpSize).Radius(jumpSize / 2)
					}
					if !disableMotion {
						jp.Transition(ui.ElementTransition{Width: true, Colors: true, Duration: 175 * time.Millisecond, Ease: motionEaseOut})
					}
					a.applyPillSurfaceSolid(jp, c, p, pillH/2, jp.Hovered(), jp.Pressed())
					if liveStreamPill {
						jp.Border(0.75, p.Accent.Alpha(mapBoolFloat(t.Dark, 0.45, 0.35)))
					}
					var pressScale float32 = 1
					pressTarget := float32(1)
					if jp.Pressed() {
						pressTarget = 0.94
					}
					if disableMotion {
						pressScale = jp.Jump("pill-press", pressTarget)
					} else {
						anim := motionPressReleaseAnim(motionMode(a.motion))
						if jp.Pressed() {
							anim = motionPressDownAnim(motionMode(a.motion))
						}
						pressScale = jp.AnimateTo("pill-press", pressTarget, anim)
					}
					jumpScale := float32(1)
					if !disableMotion && jumpProg < 0.999 {
						jumpScale = 0.92 + 0.08*jumpProg
					}
					if scale := pressScale * jumpScale; scale != 1 {
						jp.Scale(scale, scale)
					}
					jp.Children(func() {
						if liveStreamPill {
							renderSessionLoadingSprite(c, sess.ID, 12, t.Dark, p, a.agentMotionDisabled(c))
							ui.Text(c, tx.AgentStreamingLivePill()).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine()
						}
						ui.Box(c).Size(15, 15).Center().Rotate(90).Children(func() {
							agentChevronRight.standardView(c, p.Text)
						})
					})
					glideAnim := a.agentScrollGlideAnim()
					jp.OnClick(func() {
						a.touchHapticLight(c)
						pv.pinnedBottom = true
						pv.holdScrollFrames = 0
						if disableMotion {
							pv.scroll.Y = math.MaxFloat32
						} else {
							pv.scroll.ScrollTo(0, math.MaxFloat32, glideAnim)
						}
					})
				}

				// A slow fork, rewind, review, or compaction keeps a non-blocking chip
				// just above the composer: the action usually starts from a message
				// footer or the composer itself, so the status stays inside the
				// reader's visual path instead of pulling attention to the top of the
				// chat. A failure briefly replaces the spinner with its summary in the
				// same spot, so the result lands where the pending state was watched.
				// The chip stays visible after its trigger scrolls out of view, stacks
				// above the jump pill, and never takes input. Dialogs and popovers that
				// show their own progress suppress it.
				chipLabel := pendingLabel
				chipError := false
				if chipLabel == "" && noticeText != "" {
					chipLabel = noticeText
					chipError = true
				}
				if chipLabel != "" {
					pv.pendingChipLabel = chipLabel
					pv.pendingChipError = chipError
				}
				chipProg := a.agentProgress(timelineWrap, "pending-chip", chipLabel != "", c)
				if chipLabel != "" || (pv.pendingChipLabel != "" && chipProg > 0.01) {
					chipBottom := effComposerH + 16 + (jumpSize+8)*jumpProg
					chip := ui.Row(c.Key("pending-chip-"+blk.ID)).
						Absolute().Bottom(chipBottom).ZIndex(9).
						Height(28).Padding(0, 12).Gap(7).
						AlignItems(ui.Center).Justify(ui.Center).
						MaxWidth(colMaxW).
						TranslatePercent(-50, 0).Translate(0, (1-chipProg)*5).
						Opacity(chipProg).IgnoreInput(true)
					if !a.agentMotionDisabled(c) {
						chip.Transition(ui.ElementTransition{Width: true, Colors: true, Duration: 175 * time.Millisecond, Ease: motionEaseOut})
					}
					if lane.InsetEnd > 0 && lane.Width > 0 {
						chip.Left(lane.Left + lane.Width/2)
					} else {
						chip.LeftPercent(50)
					}
					a.applyPillSurfaceSolid(chip, c, p, 14, false, false)
					if pv.pendingChipError {
						chip.Border(0.5, p.Danger.Alpha(0.32))
					}
					chip.Children(func() {
						if pv.pendingChipError {
							tone := resolvePillTone("error", p)
							renderPillStatusGlyph(c, "pending-chip-glyph-"+blk.ID, tone.glyphKind, tone.indicatorColor, t.Dark, p, a.agentMotionDisabled(c))
							ui.Text(c, pv.pendingChipLabel).FontSize(11.5).FontWeight(500).TextColor(tone.titleColor).
								MaxWidth(max(float32(80), colMaxW-52)).SingleLine().Ellipsis("…")
							return
						}
						renderPixelOrbitSpinner(c, 11, t.Dark, p, a.agentMotionDisabled(c))
						ui.Text(c, pv.pendingChipLabel).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
					})
				} else if pv.pendingChipLabel != "" {
					pv.pendingChipLabel = ""
					pv.pendingChipError = false
				}
			}

			if pv != nil {
				// Lightweight bottom feather scrim behind the floating desktop composer
				// (replaces the expensive full-viewport scroll.Masks CPU bitmap).
				if !a.viewport.DockedComposer && effComposerH > 20 {
					_, activeSurface, _, _ := a.mainSurfaces(t, p)
					scrimCol := activeSurface
					if scrimCol.A == 0 {
						scrimCol = p.Canvas
					}
					if a.material != 0 {
						scrimCol.A = 255
					}
					scrimH := min(effComposerH+6, max(float32(48), pv.lastViewportH*0.5))
					fadeAt := min(float32(0.45), 34/max(scrimH, 34))
					ui.Box(c.Key("chat-composer-scrim-"+blk.ID)).
						Absolute().Left(0).Right(16).Bottom(0).Height(scrimH).ZIndex(1).
						IgnoreInput(true).
						LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
							{Color: scrimCol.Alpha(0), At: 0},
							{Color: scrimCol, At: fadeAt},
							{Color: scrimCol, At: 1},
						}})
				}
				a.renderAgentTurnMinimap(c, p, tones, tx, blk.ID, pv, colMaxW, lane)
				if pv.citationPendingReveal != nil {
					cit := *pv.citationPendingReveal
					alt := pv.citationPendingRevealAlt
					if rect, ok := pv.itemBounds[cit.MessageID]; ok && rect.H > 0 {
						pv.citationPendingReveal = nil
						pv.citationPendingRevealAlt = nil
						a.agentScrollToCitation(c, pv, rect, cit, alt)
						c.Invalidate()
					}
				}
				a.renderCitationToolbar(c, t, p, tones, tx, blk, pv, timelineWrap)
			}
		})

		a.renderAgentComposer(c, t, p, tones, tx, blk, pv, sess, paneW)
		if pv != nil {
			orbBottom := float32(16)
			if !a.viewport.DockedComposer {
				orbH := pv.composerH
				if orbH <= 0 {
					orbH = 112
				}
				orbBottom = max(float32(158), orbH+14)
			}
			a.renderTranslationSideOrb(c, t, p, tones, tx, blk, pv, a.effectivePaneEngine(blk, pv), orbBottom)
		}
	})
}

func agentDisplayTurnPreviewLabel(turn []agentTurnSegment) string {
	for _, seg := range turn {
		if seg.userItem != nil && !isInternalSchedulerHandoffPrompt(seg.userItem.Text) {
			line := firstSingleLine(seg.userItem.Text)
			if fb, ok := parseKongExtensionEventMessage(seg.userItem.Text); ok {
				line = firstSingleLine(fb.Summary)
				if line == "" {
					line = firstNonEmptyString(strings.TrimSpace(fb.Plugin), "Ryugi")
				}
			}
			if line == "" {
				continue
			}
			runes := []rune(line)
			if len(runes) > 42 {
				return string(runes[:42]) + "…"
			}
			return line
		}
	}
	return ""
}

func (a *app) renderAgentTurnMinimap(c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages, blockID string, pv *agentPaneView, colMaxW float32, lane chatCanvasLane) {
	if pv == nil || a.useTouchUI(c) {
		return
	}
	n := len(pv.turnMinimapY)
	if n < 2 {
		return
	}
	viewW := pv.chatViewportBounds.W
	if viewW <= 0 || viewW < colMaxW+44 {
		return
	}
	gutterLeft := max(float32(10), (viewW-colMaxW)*0.25-6)
	if lane.InsetEnd > 0 {
		if lane.Left < 28 {
			return
		}
		gutterLeft = max(float32(10), lane.Left*0.5-6)
	}
	viewH := pv.chatViewportBounds.H
	if viewH <= 0 {
		viewH = 720
	}

	probeY := pv.scroll.Y + viewH*0.26
	activeIdx := 0
	for i, ty := range pv.turnMinimapY {
		if ty <= probeY+8 {
			activeIdx = i
		} else {
			break
		}
	}
	if pv.pinnedBottom || (pv.scroll.MaxY > 0 && pv.scroll.Y >= pv.scroll.MaxY-2) {
		activeIdx = n - 1
	}

	// Sample evenly if there are many turns so the left-edge dot rail stays calm.
	const maxDots = 20
	var idxBuf [maxDots]int
	indices := idxBuf[:0]
	if n <= maxDots {
		for i := 0; i < n; i++ {
			indices = append(indices, i)
		}
	} else {
		for k := 0; k < maxDots; k++ {
			idx := int(math.Round(float64(k) * float64(n-1) / float64(maxDots-1)))
			if len(indices) == 0 || indices[len(indices)-1] != idx {
				indices = append(indices, idx)
			}
		}
	}

	disableMotion := a.agentMotionDisabled(c)
	glideAnim := a.agentScrollGlideAnim()
	ui.Column(c.Key("turn-minimap-"+blockID)).
		Absolute().Left(gutterLeft).TopPercent(48).TranslatePercent(0, -50).ZIndex(6).
		Gap(3).AlignItems(ui.Center).Children(func() {
		for slot, idx := range indices {
			isActive := idx == activeIdx
			if n > maxDots && !isActive && slot < len(indices)-1 {
				isActive = activeIdx >= idx && activeIdx < indices[slot+1]
			}
			tip := ""
			if idx < len(pv.turnMinimapLabels) {
				tip = pv.turnMinimapLabels[idx]
			}
			if tip == "" {
				tip = tx.AgentTurnJumpTooltip(idx + 1)
			}
			dotBtn := ui.ButtonBase(c.Key("turn-dot-"+blockID+"-"+strconv.Itoa(idx))).
				Size(12, 8).Center().Radius(4).Label(tip).Tooltip(tip)
			dotCol := p.Text.Alpha(0.26)
			dotSize := float32(3.8)
			if isActive {
				dotCol = p.Text.Alpha(0.86)
				dotSize = 4.5
			} else if dotBtn.Hovered() || dotBtn.Pressed() {
				dotCol = p.Text.Alpha(0.56)
				dotSize = 4.5
			}
			dotBtn.Children(func() {
				ui.Box(c).Size(dotSize, dotSize).Radius(dotSize / 2).Background(dotCol)
			})
			targetY := max(float32(0), pv.turnMinimapY[idx]-18)
			dotBtn.OnClick(func() {
				pv.pinnedBottom = false
				pv.holdScrollFrames = 0
				if disableMotion {
					pv.scroll.Y = targetY
				} else {
					pv.scroll.ScrollTo(0, targetY, glideAnim)
				}
			})
		}
	})
}

func (a *app) renderAgentNewSessionPane(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, m UIMetrics, tx locales.Messages, blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, sess agentsvc.Session, hasSession bool, paneW float32) {
	if !hasSession {
		a.ensurePaneComposerDraftRestored(blk, pv, proj.ID)
		a.syncDraftComposerSelection(blk, pv, proj.ID)
	} else if strings.TrimSpace(sess.UserSelection.Model) == "" && strings.TrimSpace(sess.UserSelection.Effort) == "" &&
		agentsvc.NormalizeRuntimeMode(sess.RuntimeMode) != agentsvc.RuntimeModeReadOnly {
		// An untouched empty session shows the same New Session surface as a
		// draft, so it can use the project's remembered model and effort.
		a.syncEmptySessionComposerSelection(blk, pv, proj.ID)
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	paneSID := a.blockWorkspaceServerID(blk)
	if paneSID == localServerID && proj.ID != "" {
		paneSID, _ = splitServerEntityID(proj.ID)
	}
	effModel := pv.modelOverride
	if effModel == "" && hasSession && effEngine == sess.EffectiveEngine() {
		effModel = sess.UserSelection.Model
	}
	effEffort := pv.effortOverride
	if effEffort == "" && hasSession && effEngine == sess.EffectiveEngine() {
		effEffort = sess.UserSelection.Effort
	}
	shownEffort := effEffort
	if shownEffort == "" {
		shownEffort = a.defaultEffortForEngineModel(paneSID, effEngine, effModel)
	}
	effSandbox := pv.sandboxOverride
	if effSandbox == "" {
		if hasSession && sess.RuntimeMode != "" {
			effSandbox = agentsvc.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			effSandbox = agentsvc.RuntimeModeFullAccess
		}
	}

	submitPrompt := func(raw string) {
		if (strings.TrimSpace(raw) == "" && !agentHasSendableContent(pv)) || pv.creatingSession {
			return
		}
		if !a.agentMotionDisabled(c) {
			pv.cosmos.TriggerSubmitPulse(c.Now())
		}
		a.agentSubmitOrSteer(blk.ID, agentPrepareSubmitText(pv, raw))
	}

	disableMotion := a.agentMotionDisabled(c)
	surfaceHidden := a.isMainSurfaceHidden(c)
	darkTheme := t.Dark
	heroLane := a.resolveAgentChatLane(c, blk, pv, paneW, 20, a.agentNewSessionMaxWidth(paneW))
	col := ui.Column(c.Key("new-sess-col-"+blk.ID)).Fill().Clip().Padding(16, 20+heroLane.InsetEnd, 20, 20+heroLane.InsetStart).AlignItems(ui.Center).MinWidth(0)
	if !disableMotion && !surfaceHidden {
		px, py, over := col.PointerPosition()
		pv.cosmos.RecordPointer(c.Now(), px, py, over)
		col.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				pv.cosmos.SummonStarfuryClick(ev.Time, a.agent.cosmosSeedOverride, ev.X, ev.Y)
			}
			return false
		})
	}
	col.Draw(func(pt *ui.Painter, box ui.Rect) {
		a.drawAgentNewSessionCosmos(pt, box, darkTheme, p, pv, disableMotion || surfaceHidden)
	}).Children(func() {
		// Golden-section vertical focal composition (38.2% top / 61.8% bottom).
		ui.Box(c).Grow(goldenMinor).MinHeight(4)

		ui.Column(c.Key("new-sess-center-" + blk.ID)).FillWidth().MaxWidth(a.agentNewSessionMaxWidth(paneW)).MinWidth(0).Gap(13).AlignItems(ui.Center).
			HandleInput(func(ui.InputEvent) bool { return false }).Children(func() {
			a.renderRuntimeSetupBanners(c, p, tones, tx, blk, effEngine, paneSID)

			// Hero Title
			ui.Column(c.Key("new-sess-hero-" + blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				greeting := tx.AgentEmptySessionReady()
				ui.Row(c.Key("new-sess-title-" + blk.ID)).Wrap().Justify(ui.Center).AlignItems(ui.Center).
					Role(ui.RoleHeading).Level(1).Label(greeting).Children(func() {
					ui.Text(c, greeting).FontSize(26).FontWeight(500).TextColor(p.Text).TextAlign(ui.Center)
				})
			})

			if paneSID == localServerID {
				if a.serverConnectionLost() {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				}
			} else if conn, ok := a.remoteConnSnapshot(paneSID); !ok || !conn.connected {
				if conn.connecting {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				} else {
					a.renderAgentNoticeBanner(c, p, "warning", tx.RemoteHostNotConnected(a.serverLabel(paneSID)))
				}
			}

			// Composer Card + Bottom Context Metadata Strip (unified with active chat)
			a.renderComposerTranslationErrorBar(c, p, tones, tx, blk, pv)
			a.renderAgentUnifiedComposer(c, t, p, tones, tx, blk, pv, proj, true, effModel, shownEffort, effSandbox, false, true, 0, submitPrompt, nil)
		})

		ui.Box(c).Grow(goldenInv).MinHeight(8)
		a.renderTranslationSideOrb(c, t, p, tones, tx, blk, pv, effEngine, 22)
	})
}

func (a *app) composerMetaControlHeight(c *ui.Context) float32 {
	if a.viewport.DockedComposer && a.viewport.IsCompact() && a.viewport.KeyboardOpen {
		return 34
	}
	return workspaceControlSize(c, 26)
}

type agentBottomSheetOpenKey struct {
	tag string
	ptr *string
}

func (a *app) agentBottomProjectSelect(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, selected *string, proj agentsvc.Project) ui.Element {
	projSID, _ := splitServerEntityID(proj.ID)
	canRevealProj := proj.ID != "" && !proj.IsCreation() && a.canOpenInLocalHostShell(projSID)
	projDisplay := a.projectDisplayName(tx, proj)
	projLabel := projDisplay
	if a.hasRemoteHosts() && proj.ID != "" && !proj.IsCreation() {
		projLabel = a.serverLabel(projSID) + " · " + projDisplay
	}
	shownText := projLabel
	maxLabelW := float32(210)
	metaPadX := float32(4)
	metaGap := float32(3)
	if a.viewport.DockedComposer && a.viewport.IsCompact() {
		shownText = projDisplay
		maxLabelW = 92
		metaPadX = 4
		metaGap = 3
	}

	if isPhoneWorkspace(c) {
		surf := a.agentSurfaces(t, p)
		disableMotion := a.agentMotionDisabled(c)
		sheetOpen := ui.Local(c.Root(), agentBottomSheetOpenKey{"bottom-project-sheet", selected}, func() bool { return false })
		b := ui.ButtonBase(c).
			Height(a.composerMetaControlHeight(c)).Padding(0, metaPadX).Radius(6).Gap(metaGap).AlignItems(ui.Center).
			Shrink(1).MinWidth(workspaceControlSize(c, 0)).Role(ui.RolePopUpButton).
			Label(projLabel).Tooltip(displayHomePath(proj.RootPath))
		if b.Pressed() {
			b.Background(p.Pressed)
		} else if *sheetOpen {
			b.Background(surf.RowSelected)
		}
		applyTouchPressScale(c, b, 0.96, disableMotion)
		b.Children(func() {
			agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, shownText).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(maxLabelW).MinWidth(0)
			chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
		})
		b.OnClick(func() {
			a.touchHapticSelection(c)
			*sheetOpen = !*sheetOpen
		})
		multiHost := a.hasRemoteHosts()
		phonePopoverOrSheet(c, fmt.Sprintf("bottom-proj-sheet-%p", selected), b, sheetOpen, projLabel,
			surf.PopoverBg, surf.PopoverBorder, func() { a.blurFocusedInputs(c) }, func(panel ui.Element, _ bool) {
				ui.Scroll(c.Key("bottom-proj-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Gap(3).Padding(4, 0, 8, 0).Children(func() {
						userProjs := a.agentUserProjects()
						for _, pItem := range userProjs {
							itemProj := pItem
							isActive := itemProj.ID == proj.ID
							itemLabel := a.projectDisplayName(tx, itemProj)
							if multiHost {
								pSID, _ := splitServerEntityID(itemProj.ID)
								itemLabel = a.serverLabel(pSID) + " · " + itemLabel
							}
							row := ui.ButtonBase(c.Key("bottom-proj-opt-"+itemProj.ID)).FillWidth().Height(44).Padding(0, 12).Radius(10).
								Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(itemLabel).AccessSelected(isActive)
							if row.Pressed() {
								row.Background(p.Pressed)
							} else if isActive {
								row.Background(surf.RowSelected)
							}
							applyTouchPressScale(c, row, 0.98, disableMotion)
							row.Children(func() {
								renderProjectMonogram(c, t.Dark, p, itemProj.Name, 20, 5, 10.5, false)
								ui.Text(c, itemLabel).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								if itemProj.PinnedAt != nil {
									agentPinFillIcon.standardView(c, tones.Tertiary).Shrink(0)
								}
								if isActive {
									checkIcon.standardView(c, p.Accent).Shrink(0)
								}
							})
							row.OnClick(func() {
								a.touchHapticSelection(c)
								if selected != nil {
									*selected = itemProj.ID
								}
								*sheetOpen = false
								c.Invalidate()
							})
						}
						if len(userProjs) > 0 {
							ui.Box(c).Height(1).FillWidth().Margin(3, 4).Background(surf.PopoverBorder)
						}
						addRow := ui.ButtonBase(c.Key("bottom-proj-add")).FillWidth().Height(44).Padding(0, 12).Radius(10).
							Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(tx.AgentAddProject())
						if addRow.Pressed() {
							addRow.Background(p.Pressed)
						}
						applyTouchPressScale(c, addRow, 0.98, disableMotion)
						addRow.Children(func() {
							newTabIcon.standardView(c, p.Accent).Shrink(0)
							ui.Text(c, tx.AgentAddProject()).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Grow(1)
						})
						addRow.OnClick(func() {
							a.touchHapticSelection(c)
							if selected != nil {
								*selected = "__add_project__"
							}
							*sheetOpen = false
							c.Invalidate()
						})
						for _, rec := range a.remoteHostsSnapshot() {
							hostRec := rec
							if hostRec.Disabled {
								continue
							}
							conn, ok := a.remoteConnSnapshot(hostRec.ID)
							if !ok || !conn.connected {
								continue
							}
							rLbl := tx.RemoteOpenFolderOnHost(displayHostLabel(hostRec.Label))
							rRow := ui.ButtonBase(c.Key("bottom-proj-add-remote-"+hostRec.ID)).FillWidth().Height(44).Padding(0, 12).Radius(10).
								Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(rLbl)
							if rRow.Pressed() {
								rRow.Background(p.Pressed)
							}
							applyTouchPressScale(c, rRow, 0.98, disableMotion)
							rRow.Children(func() {
								newTabIcon.standardView(c, p.Accent).Shrink(0)
								ui.Text(c, rLbl).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
							})
							rRow.OnClick(func() {
								a.touchHapticSelection(c)
								if selected != nil {
									*selected = "__add_remote_project__:" + hostRec.ID
								}
								*sheetOpen = false
								c.Invalidate()
							})
						}
					})
				})
			})
		return b
	}

	sel := ui.SelectBase(c, selected)
	b := sel.Trigger
	b.Height(a.composerMetaControlHeight(c)).Padding(0, metaPadX).Radius(6).Gap(metaGap).AlignItems(ui.Center).Shrink(1).MinWidth(workspaceControlSize(c, 0)).
		Label(projLabel).Tooltip(displayHomePath(proj.RootPath))
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if touchHover(c, b) {
		b.Background(p.Hover)
	}
	b.Children(func() {
		agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, shownText).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(maxLabelW).MinWidth(0)
		chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
	})

	folderServices := c.Services()
	revealIc := folderIcon
	copyPathIc := copyIcon
	var hdrProjItems []phoneActionSheetItem
	if canRevealProj {
		rootPath := proj.RootPath
		hdrProjItems = append(hdrProjItems, phoneActionSheetItem{
			label: tx.FilePreviewRevealInFinder(),
			icon:  &revealIc,
			run: func() {
				if a.runtimeReady && rootPath != "" {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(rootPath)
				}
			},
		})
	}
	if proj.RootPath != "" {
		rootPath := proj.RootPath
		hdrProjItems = append(hdrProjItems, phoneActionSheetItem{
			label: tx.AgentCopyPath(),
			icon:  &copyPathIc,
			run: func() {
				folderServices.WriteClipboard(rootPath)
			},
		})
	}
	a.attachAdaptiveContextMenu(c, p, b, "hdr-proj-actions-"+proj.ID, shownText, hdrProjItems)

	a.populateAgentProjectPopup(c, sel, t, p, tones, tx, proj.ID)
	return b
}

func (a *app) populateAgentProjectPopup(c *ui.Context, sel ui.SelectParts[string], t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, currentProjID string) {
	surf := a.agentSurfaces(t, p)
	multiHost := a.hasRemoteHosts()
	if isPhoneWorkspace(c) {
		b := sel.Trigger
		if b.Changed() {
			a.touchHapticSelection(c)
		}
		st := ui.Local(b, "phone-proj-select-sheet", func() phoneSelectSheetState { return phoneSelectSheetState{} })
		if sel.Open() != st.lastSelOpen {
			st.sheetOpen = sel.Open()
		}
		phonePopoverOrSheet(c, "hdr-proj-sheet-"+currentProjID, b, &st.sheetOpen, tx.PaletteSectionProjects(), surf.PopoverBg, surf.PopoverBorder, nil, func(_ ui.Element, _ bool) {
			ui.Scroll(c.Key("hdr-proj-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Role(ui.RoleListBox).Children(func() {
					userProjs := a.agentUserProjects()
					for _, pItem := range userProjs {
						isActive := pItem.ID == currentProjID
						itemLabel := a.projectDisplayName(tx, pItem)
						if multiHost {
							pSID, _ := splitServerEntityID(pItem.ID)
							itemLabel = a.serverLabel(pSID) + " · " + itemLabel
						}
						item := sel.Item(pItem.ID).FillWidth().Row().AlignItems(ui.Center).Gap(10).
							MinHeight(46).Padding(8, 12).Radius(10).Label(itemLabel)
						switch {
						case item.Pressed():
							item.Background(p.Pressed)
						case isActive:
							item.Background(surf.RowSelected).Border(0.5, p.Accent.Alpha(0.35))
						}
						applyTouchPressScale(c, item, 0.985, a.agentMotionDisabled(c))
						item.Children(func() {
							renderProjectMonogram(c, t.Dark, p, pItem.Name, 22, 6, 10.5, false)
							txt := ui.Text(c, itemLabel).FontSize(14).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if isActive {
								txt.FontWeight(600).TextColor(p.Accent)
							}
							if pItem.PinnedAt != nil {
								agentPinFillIcon.standardView(c, tones.Tertiary).Shrink(0)
							}
							if isActive {
								checkIcon.standardView(c, p.Accent).Shrink(0)
							}
						})
					}
					if len(userProjs) > 0 {
						ui.Box(c).Height(0.5).FillWidth().Margin(3, 0).Background(surf.PopoverBorder)
					}
					addItem := sel.Item("__add_project__").FillWidth().Row().AlignItems(ui.Center).Gap(10).
						MinHeight(46).Padding(8, 12).Radius(10).Label(tx.AgentAddProject())
					if addItem.Pressed() {
						addItem.Background(p.Pressed)
					}
					applyTouchPressScale(c, addItem, 0.985, a.agentMotionDisabled(c))
					addItem.Children(func() {
						newTabIcon.standardView(c, p.Accent).Shrink(0)
						ui.Text(c, tx.AgentAddProject()).FontSize(14).FontWeight(500).TextColor(p.Accent).SingleLine()
					})
				})
			})
		})
		if !st.sheetOpen && sel.Open() {
			sel.SetOpen(false)
		}
		st.lastSelOpen = sel.Open()
		return
	}
	itemH := workspaceControlSize(c, 26)
	sel.Popup(func(panel ui.Element) {
		panel.Margin(4, 0, 0, 0).Padding(4).Radius(8).MinWidth(200).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.22))
		userProjs := a.agentUserProjects()
		for _, pItem := range userProjs {
			isActive := pItem.ID == currentProjID
			itemLabel := a.projectDisplayName(tx, pItem)
			if multiHost {
				pSID, _ := splitServerEntityID(pItem.ID)
				itemLabel = a.serverLabel(pSID) + " · " + itemLabel
			}
			item := sel.Item(pItem.ID).Row().AlignItems(ui.Center).Gap(8).
				Height(itemH).Padding(0, 10).Radius(5).Label(itemLabel)
			if item.Highlighted() {
				item.Background(surf.RowSelected)
			}
			item.Children(func() {
				renderProjectMonogram(c, t.Dark, p, pItem.Name, 17, 4, 9.5, false)
				ui.Text(c, itemLabel).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if pItem.PinnedAt != nil {
					agentPinFillIcon.standardView(c, tones.Tertiary).Shrink(0)
				}
				if isActive {
					checkIcon.standardView(c, p.Accent).Shrink(0)
				} else {
					ui.Box(c).Size(16, 16).Shrink(0)
				}
			})
		}
		if a.isDesktopPlatform() && runtime.GOOS == "darwin" && !a.hasCreationProject() {
			seLabel := tx.CreationSessionTitle()
			seItem := sel.Item(virtualCreationProjectID).Row().AlignItems(ui.Center).Gap(8).
				Height(itemH).Padding(0, 10).Radius(5).Label(seLabel)
			if seItem.Highlighted() {
				seItem.Background(surf.RowSelected)
			}
			seItem.Children(func() {
				renderProjectMonogram(c, t.Dark, p, agentsvc.CreationProjectName, 17, 4, 9.5, false)
				ui.Text(c, seLabel).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				ui.Box(c).Size(16, 16).Shrink(0)
			})
		}
		if len(userProjs) > 0 || (a.isDesktopPlatform() && runtime.GOOS == "darwin" && !a.hasCreationProject()) {
			ui.Box(c).Height(1).FillWidth().Margin(3, 4).Background(surf.PopoverBorder)
		}
		addItem := sel.Item("__add_project__").Row().AlignItems(ui.Center).Gap(8).
			Height(itemH).Padding(0, 10).Radius(5).Label(tx.AgentAddProject())
		if addItem.Highlighted() {
			addItem.Background(surf.RowSelected)
		}
		addItem.Children(func() {
			newTabIcon.standardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, tx.AgentAddProject()).FontSize(12).SingleLine().Grow(1)
		})
		for _, rec := range a.remoteHostsSnapshot() {
			hostRec := rec
			if hostRec.Disabled {
				continue
			}
			conn, ok := a.remoteConnSnapshot(hostRec.ID)
			if !ok || !conn.connected {
				continue
			}
			rLbl := tx.RemoteOpenFolderOnHost(displayHostLabel(hostRec.Label))
			rItem := sel.Item("__add_remote_project__:"+hostRec.ID).Row().AlignItems(ui.Center).Gap(8).
				Height(itemH).Padding(0, 10).Radius(5).Label(rLbl)
			if rItem.Highlighted() {
				rItem.Background(surf.RowSelected)
			}
			rItem.Children(func() {
				newTabIcon.standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, rLbl).FontSize(12).SingleLine().Ellipsis("…").Grow(1)
			})
		}
	})
}

func agentSandboxIcon(mode string) iconRef {
	switch agentsvc.NormalizeRuntimeMode(mode) {
	case agentsvc.RuntimeModeReadOnly:
		return agentShieldReadIcon
	case agentsvc.RuntimeModeFullAccess:
		return agentShieldFullIcon
	default:
		return agentShieldWriteIcon
	}
}

func (a *app) agentSandboxSelect(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, selected *string, effective string, iconOnly bool, onSelect func(string)) ui.Element {
	eff := agentsvc.NormalizeRuntimeMode(effective)
	options := []selectOption{
		{Value: agentsvc.RuntimeModeFullAccess, Label: tx.AgentSandboxFullAccess()},
		{Value: agentsvc.RuntimeModeWorkspaceWrite, Label: tx.AgentSandboxWorkspaceWrite()},
		{Value: agentsvc.RuntimeModeReadOnly, Label: tx.AgentSandboxReadOnly()},
	}
	surf := a.agentSurfaces(t, p)
	shownLabel := tx.AgentSandboxFullAccess()
	for _, opt := range options {
		if opt.Value == eff {
			shownLabel = opt.Label
			break
		}
	}

	compactSand := iconOnly || (a.viewport.DockedComposer && a.viewport.IsCompact() && a.viewport.UsableW < 460)
	sandPadX := float32(7)
	sandGap := float32(5)
	if compactSand {
		sandPadX = 5
		sandGap = 3
	}
	iconColor := tones.Secondary
	labelColor := tones.Secondary
	if eff == agentsvc.RuntimeModeFullAccess {
		iconColor = p.Warning
	}

	if isPhoneWorkspace(c) {
		disableMotion := a.agentMotionDisabled(c)
		sheetOpen := ui.Local(c.Root(), agentBottomSheetOpenKey{"sandbox-sheet", selected}, func() bool { return false })
		b := ui.ButtonBase(c).
			Height(a.composerMetaControlHeight(c)).Padding(0, sandPadX).Radius(6).Gap(sandGap).
			AlignItems(ui.Center).Shrink(0).Role(ui.RolePopUpButton).Label(shownLabel)
		if b.Pressed() {
			b.Background(p.Pressed)
		} else if *sheetOpen {
			b.Background(surf.RowSelected)
		}
		applyTouchPressScale(c, b, 0.95, disableMotion)
		b.Children(func() {
			agentSandboxIcon(eff).standardView(c, iconColor).Shrink(0)
			if !compactSand {
				ui.Text(c, shownLabel).FontSize(12).TextColor(labelColor).SingleLine()
			}
			chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
		})
		b.OnClick(func() {
			a.touchHapticSelection(c)
			*sheetOpen = !*sheetOpen
		})
		phonePopoverOrSheet(c, fmt.Sprintf("sandbox-sheet-%p", selected), b, sheetOpen, shownLabel,
			surf.PopoverBg, surf.PopoverBorder, func() { a.blurFocusedInputs(c) }, func(panel ui.Element, _ bool) {
				ui.Column(c).FillWidth().Gap(4).Padding(4, 0, 8, 0).Children(func() {
					for _, opt := range options {
						itemOpt := opt
						isActive := itemOpt.Value == eff
						row := ui.ButtonBase(c.Key("sandbox-opt-"+itemOpt.Value)).
							FillWidth().Height(46).Padding(0, 14).Radius(10).Gap(10).
							AlignItems(ui.Center).Justify(ui.Start).Label(itemOpt.Label).AccessSelected(isActive)
						if row.Pressed() {
							row.Background(p.Pressed)
						} else if isActive {
							row.Background(surf.RowSelected)
						}
						applyTouchPressScale(c, row, 0.98, disableMotion)
						rowIconCol := tones.Secondary
						if itemOpt.Value == agentsvc.RuntimeModeFullAccess {
							rowIconCol = p.Warning
						} else if isActive {
							rowIconCol = p.Accent
						}
						row.Children(func() {
							agentSandboxIcon(itemOpt.Value).standardView(c, rowIconCol).Shrink(0)
							ui.Text(c, itemOpt.Label).FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
							if isActive {
								checkIcon.standardView(c, p.Accent).Shrink(0)
							}
						})
						row.OnClick(func() {
							a.touchHapticSelection(c)
							if selected != nil {
								*selected = itemOpt.Value
							}
							if onSelect != nil {
								onSelect(itemOpt.Value)
							}
							*sheetOpen = false
							c.Invalidate()
						})
					}
				})
			})
		return b
	}

	sel := ui.SelectBase(c, selected)
	b := sel.Trigger
	b.Height(a.composerMetaControlHeight(c)).Padding(0, sandPadX).Radius(6).Gap(sandGap).AlignItems(ui.Center).Shrink(0).Label(shownLabel)
	if iconOnly {
		b.Tooltip(shownLabel)
	}
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if touchHover(c, b) {
		b.Background(surf.RowHover)
	}
	b.Children(func() {
		agentSandboxIcon(eff).standardView(c, iconColor).Shrink(0)
		if !compactSand {
			ui.Text(c, shownLabel).FontSize(12).TextColor(labelColor).SingleLine()
		}
		chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
	})

	sel.Popup(func(panel ui.Element) {
		panel.Margin(4, 0, 0, 0).Padding(4).Radius(8).MinWidth(172).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.22))
		for _, opt := range options {
			isActive := opt.Value == eff
			item := sel.Item(opt.Value).Row().AlignItems(ui.Center).Gap(8).
				Height(workspaceControlSize(c, 26)).Padding(0, 10).Radius(5).Label(opt.Label)
			if onSelect != nil {
				value := opt.Value
				item.OnClick(func() {
					if selected != nil {
						*selected = value
					}
					onSelect(value)
				})
			}
			if item.Highlighted() {
				item.Background(surf.RowSelected)
			}
			itemIconColor := tones.Secondary
			if opt.Value == agentsvc.RuntimeModeFullAccess {
				itemIconColor = p.Warning
			}
			item.Children(func() {
				agentSandboxIcon(opt.Value).standardView(c, itemIconColor).Shrink(0)
				ui.Text(c, opt.Label).FontSize(12).SingleLine().Grow(1)
				if isActive {
					checkIcon.standardView(c, p.Accent).Shrink(0)
				} else {
					ui.Box(c).Size(16, 16).Shrink(0)
				}
			})
		}
	})
	return b
}

func (a *app) renderAgentEmptyPane(c *ui.Context, t *ui.Theme, tones agentTones, p uiPalette, m UIMetrics, tx locales.Messages, blk *UIBlock, pv *agentPaneView) {
	if len(a.agentUserProjects()) == 0 {
		disableMotion := a.agentMotionDisabled(c)
		surfaceHidden := a.isMainSurfaceHidden(c)
		darkTheme := t.Dark
		title, detail := tx.AgentEmptyNoProjectTitle(), tx.AgentEmptyNoProjectBody()
		projectAction := tx.AgentAddProject()
		if !a.isDesktopPlatform() && a.connectedProjectPickerServer(blk.ID) == "" {
			title, detail = tx.RemoteHostsTitle(), ""
			projectAction = tx.RemoteManageHosts()
		}
		col := ui.Column(c.Key("chat-empty-"+blk.ID)).Fill().Clip().Padding(12, 32, 16, 32).AlignItems(ui.Center).MinWidth(0)
		dragOver := false
		if a.isDesktopPlatform() {
			dragOver = col.FileDragOver()
			if dropped := col.DroppedFiles(); len(dropped) > 0 {
				a.agentAddDroppedProjectPaths(blk.ID, dropped)
			}
		}
		if !disableMotion {
			px, py, over := col.PointerPosition()
			pv.emptyFluid.syncPointer(c.Now(), px, py, over)
			col.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					pv.emptyFluid.emitWave(ev.Time, ev.X, ev.Y, 220, 0.28, 0.78)
				}
				return false
			})
		}
		col.Draw(func(pt *ui.Painter, box ui.Rect) {
			a.drawEmptyProjectFluid(pt, box, darkTheme, p, &pv.emptyFluid, disableMotion, surfaceHidden)
		}).Children(func() {
			ui.Box(c).Grow(goldenMinor).MinHeight(0)

			hero := ui.Column(c.Key("chat-empty-hero-"+blk.ID)).FillWidth().MaxWidth(480).MinWidth(0).Padding(13, 21).Radius(13).Gap(8).AlignItems(ui.Center)
			if dragOver {
				if darkTheme {
					hero.Background(p.AccentContainer.Alpha(0.32)).Border(1.5, p.Accent)
				} else {
					hero.Background(p.AccentContainer.Alpha(0.42)).Border(1.5, p.Accent)
				}
			}
			hero.Children(func() {
				ui.Row(c).Justify(ui.Center).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					renderPixelPlanetBadge(c, 20, darkTheme, p)
					ui.Text(c, title).Role(ui.RoleHeading).Level(1).FontSize(m.PageTitleFont + 2).FontWeight(600).TextColor(p.Text)
				})
				if detail != "" {
					ui.Text(c, detail).FontSize(m.SmallFont + 0.5).TextColor(tones.Secondary).TextAlign(ui.Center)
				}
				actionsRow := ui.Row(c).FillWidth().Wrap().Gap(8).Padding(6, 0, 0, 0).Justify(ui.Center)
				actionsRow.Children(func() {
					btnLabel := projectAction
					if dragOver {
						btnLabel = tx.AgentEmptyDropFolderHint()
					}
					btnTip := projectAction
					if sc := a.shortcutDisplayFor("session.new"); sc != "" {
						btnTip += "  " + sc
					}
					btnH := a.touchControlSize(c, 36)
					narrowBtn := a.viewport.IsCompactOrShort()
					btn := ui.ButtonBase(c.Key("empty-add-project-"+blk.ID)).Height(btnH).Padding(0, 16).Radius(10).Gap(8).
						AlignItems(ui.Center).Justify(ui.Center).Label(btnLabel).Tooltip(btnTip)
					if narrowBtn {
						btn.FillWidth()
					}
					var bg, hoverBg ui.Color
					border := p.BorderStrong
					switch {
					case !darkTheme && a.material != 0:
						bg = p.SurfaceRaised
						hoverBg = ui.Hex("#ffffff")
					case !darkTheme && a.material == 0:
						bg = ui.RGBA(255, 255, 255, 0.88)
						hoverBg = ui.RGBA(255, 255, 255, 0.97)
					case darkTheme && a.material != 0:
						bg = p.SurfaceRaised
						hoverBg = p.SurfaceRaised.Mix(ui.Hex("#ffffff"), 0.06)
					default:
						bg = ui.RGBA(36, 35, 34, 0.86)
						hoverBg = ui.RGBA(46, 44, 42, 0.92)
					}
					switch {
					case btn.Pressed():
						btn.Background(p.Pressed.Mix(bg, 0.55)).Border(1, p.Accent.Alpha(0.65))
						if !disableMotion {
							btn.Scale(0.985, 0.985)
						}
					case btn.Hovered() || dragOver:
						btn.Background(hoverBg).Border(1, p.Accent.Alpha(0.58))
						if darkTheme {
							btn.Shadow(0, 6, 18, -2, ui.RGBA(0, 0, 0, 0.36))
						} else {
							btn.Shadow(0, 5, 16, -2, ui.RGBA(18, 16, 14, 0.11))
						}
					default:
						btn.Background(bg).Border(1, border)
						if darkTheme {
							btn.Shadow(0, 4, 12, -2, ui.RGBA(0, 0, 0, 0.28))
						} else {
							btn.Shadow(0, 3, 10, -2, ui.RGBA(18, 16, 14, 0.07))
						}
					}
					btn.Children(func() {
						agentFolderPlusIcon.standardView(c, p.Accent).Shrink(0)
						ui.Text(c, btnLabel).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					btn.OnClick(func() {
						a.agentOpenProjectPicker(blk.ID)
					})
					if !a.isDesktopPlatform() && a.connectedProjectPickerServer(blk.ID) == "" {
						services := c.Services()
						qrBtn := settingsButton(c, "empty-scan-qr-"+blk.ID, p, tx.RemoteScanQR()).
							Height(btnH).Padding(0, 14).Radius(10).
							OnClick(a.openMobileQRScanner)
						pasteBtn := settingsButton(c, "empty-paste-pair-"+blk.ID, p, tx.RemotePastePairing()).
							Height(btnH).Padding(0, 14).Radius(10).
							OnClick(func() {
								a.pairRemoteHostFromInput(services.ReadClipboard())
							})
						if narrowBtn {
							qrBtn.FillWidth()
							pasteBtn.FillWidth()
						}
					}
				})
			})

			ui.Box(c).Grow(goldenInv).MinHeight(0)
		})
		return
	}

	renderTitle := func(title string) {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			renderPixelPlanetBadge(c, 18, c.Theme().Dark, p)
			ui.Text(c, title).FontSize(m.PageTitleFont).FontWeight(600).TextColor(p.Text)
		})
	}
	// Keep the empty-state card compact at the top of the pane so Y >= 210 stays bare surface.
	ui.Column(c.Key("chat-empty-"+blk.ID)).Padding(14, 18).Gap(6).MaxWidth(520).MinWidth(0).Shrink(0).Children(func() {
		proj, ok := a.agentFindProject(a.agent.selectedProjectID)
		if !ok {
			proj, _ = a.agentDefaultProject()
		}
		renderTitle(tx.AgentEmptyNoSessionTitle())
		ui.Text(c, tx.AgentEmptyNoSessionBody(a.projectDisplayName(tx, proj))).FontSize(m.SmallFont).TextColor(tones.Secondary)
		ui.Row(c).Padding(4, 0, 0, 0).Gap(8).Wrap().Children(func() {
			emptyNewBtn := ui.ButtonBase(c.Key("empty-new-session-"+blk.ID)).
				Height(32).Padding(0, 14, 0, 12).Gap(7).
				AlignItems(ui.Center).Justify(ui.Center).Label(tx.AgentNewSession())
			disableEmptyPillMotion := a.pillMotionDisabled(c)
			a.applyPillButtonSurface(emptyNewBtn, c, p, 16, false, disableEmptyPillMotion, 0.94)
			emptyWarpSt := a.attachPillStarshipWarp(emptyNewBtn, c, p, 16, false, disableEmptyPillMotion)
			emptyNewBtn.Children(func() {
				renderPillPixelKongIcon(c, 14, 14, t.Dark, p, emptyWarpSt, disableEmptyPillMotion)
				ui.Text(c, tx.AgentNewSession()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			emptyNewBtn.OnClick(func() {
				a.agentCreateSession(proj.ID, blk.ID)
			})
		})
	})
}

// renderCodexSystemNotice centers a system-level hint between two rules
// so it reads as a timeline divider rather than as message text. The rules
// are a full DIP tall like ui.Divider: a 0.5 DIP hairline can snap away at
// 1x scale when its edges round to the same pixel.
func renderAgentSystemNotice(c *ui.Context, key, text string, tones agentTones) {
	ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(12).Shrink(1).Height(1).Background(tones.CardBorder)
		ui.Text(c, text).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Selectable()
		ui.Box(c).Grow(1).MinWidth(12).Shrink(1).Height(1).Background(tones.CardBorder)
	})
}

// renderCodexHistoryEarlierControl replaces the static truncation banner with
// a divider control that pages older turns into the timeline on demand.
func (a *app) renderAgentHistoryEarlierControl(c *ui.Context, sessionID string, sv *agentSessionView, tones agentTones, p uiPalette, tx locales.Messages) {
	label := tx.AgentHistoryLoadEarlier()
	if sv.olderBusy {
		label = tx.AgentHistoryLoadingEarlier()
	}
	key := "chat-history-earlier-" + sessionID
	ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
		btn := ui.ButtonBase(c.Key(key+"-btn")).Height(workspaceControlSize(c, 24)).Padding(0, 10).Radius(12).
			AlignItems(ui.Center).Justify(ui.Center).Label(label)
		if btn.Hovered() && !sv.olderBusy {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			color := tones.Secondary
			if btn.Hovered() && !sv.olderBusy {
				color = p.Text
			}
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
		})
		btn.OnClick(func() {
			if sv.olderBusy {
				return
			}
			if a.agentOlderUnsupported(sessionID, sv) {
				a.queueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
				return
			}
			a.agentLoadOlderSession(sessionID)
		})
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
	})
}

func (a *app) renderAgentTurnOmittedControl(c *ui.Context, sessionID, turnID string, om *agentTurnOmittedState, sv *agentSessionView, tones agentTones, p uiPalette, tx locales.Messages) {
	if om == nil || om.Count <= 0 {
		return
	}
	label := tx.AgentTurnLoadEarlierSteps(om.Count)
	if om.Busy {
		label = tx.AgentTurnLoadingEarlierSteps()
	}
	key := "chat-turn-omitted-" + sessionID + "-" + turnID
	ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
		btn := ui.ButtonBase(c.Key(key+"-btn")).Height(workspaceControlSize(c, 24)).Padding(0, 10).Radius(12).
			AlignItems(ui.Center).Justify(ui.Center).Label(label)
		if btn.Hovered() && !om.Busy {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			color := tones.Secondary
			if btn.Hovered() && !om.Busy {
				color = p.Text
			}
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
		})
		btn.OnClick(func() {
			if om.Busy {
				return
			}
			if a.agentPullUnsupported(sessionID, sv) {
				a.queueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
				return
			}
			a.agentLoadTurnItems(sessionID, turnID)
		})
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
	})
}

func (a *app) renderAgentItemPullStatus(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, sessionID string, sv *agentSessionView, item *agentRenderItem, key string) {
	if item == nil || !item.DetailTruncated {
		return
	}
	disableMotion := a.agentMotionDisabled(c)
	if item.DetailLoading {
		ui.Row(c.Key(key + "-loading")).MinHeight(workspaceControlSize(c, 22)).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(11, 11).Center().Shrink(0).Children(func() {
				renderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
			})
			ui.Text(c, tx.AgentItemLoadingFull()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
		return
	}
	label := tx.AgentItemLoadFull()
	btn := ui.ButtonBase(c.Key(key+"-btn")).Height(workspaceControlSize(c, 22)).Padding(0, 9).Radius(11).
		AlignItems(ui.Center).Justify(ui.Center).Label(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	} else {
		btn.Background(tones.CardBg)
	}
	btn.Border(0.5, tones.CardBorder)
	btn.Children(func() {
		color := tones.Secondary
		if btn.Hovered() || btn.Pressed() {
			color = p.Text
		}
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(color).SingleLine()
	})
	btn.OnClick(func() {
		if sessionID == "" || item.ID == "" {
			return
		}
		if a.agentPullUnsupported(sessionID, sv) {
			a.queueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
			return
		}
		item.DetailError = false
		a.agentPullItemDetail(sessionID, item.TurnID, item.ID)
	})
}

func (a *app) renderAgentNoticeBanner(c *ui.Context, p uiPalette, status, msg string) {
	tone := resolvePillTone(status, p)
	banner := ui.Row(c).FillWidth().MinHeight(36).Padding(8, 12, 8, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "banner-glyph", tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		ui.Text(c, displayHomeText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0).Selectable()
	})
}

func (a *app) renderCodexMissingBinaryBanner(c *ui.Context, p uiPalette, tx locales.Messages) {
	hasControlBackend := a.hasControlBackendFor(localServerID)
	binSt := a.currentCodexBinaryState()
	active := codexBinaryPhaseActive(binSt.Phase)
	if !hasControlBackend || (!binSt.CanInstallManaged && !active) {
		a.renderAgentNoticeBanner(c, p, "warning", tx.CodexStatusMissingBinary())
		return
	}

	tone := resolvePillTone("warning", p)
	msg := tx.CodexStatusMissingBinary()
	if active {
		msg = msg + " · " + codexBinStatusSummary(tx, binSt)
	} else if errMsg := codexBinErrorMessage(tx, binSt); errMsg != "" && binSt.Phase == agentsvc.BinaryPhaseFailed {
		msg = errMsg
	}

	banner := ui.Row(c.Key("missing-bin-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "missing-bin-glyph", tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		ui.Text(c, displayHomeText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0).Selectable()

		if binSt.Phase == agentsvc.BinaryPhaseDownloading || binSt.Phase == agentsvc.BinaryPhaseUpdating {
			cancelBtn := ui.ButtonBase(c.Key("codex-banner-cancel-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).
				Label(tx.CodexBinCancelAction()).
				Disabled(a.agent.binaryReqBusy)
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(a.cancelCodexBinaryInstallAsync)
			return
		}

		label := tx.CodexBinInstallAction()
		if binSt.Phase == agentsvc.BinaryPhaseFailed || binSt.Phase == agentsvc.BinaryPhaseCancelled {
			label = tx.CodexBinRetryAction()
		}
		installBtn := ui.ButtonBase(c.Key("codex-banner-install-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).
			Label(label).
			Disabled(a.agent.binaryReqBusy || active)
		if installBtn.Pressed() {
			installBtn.Background(p.Accent.Alpha(0.85))
			if !a.agentMotionDisabled(c) {
				installBtn.Scale(0.96, 0.96)
			}
		}
		installBtn.Children(func() {
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		installBtn.OnClick(func() {
			a.installCodexBinaryAsync(false)
		})
	})
}

func formatAgentReconnectNotice(tx locales.Messages, sv *agentSessionView) string {
	if sv == nil || sv.retryNotice == "" {
		return ""
	}
	if sv.retryAttempt > 0 && sv.retryMax > 0 {
		return tx.AgentReconnectingProgressFmt(strconv.Itoa(sv.retryAttempt), strconv.Itoa(sv.retryMax))
	}
	if _, _, detail, isReconnect := parseAgentReconnectProgress(sv.retryNotice); isReconnect {
		if detail == "" {
			return tx.AgentReconnectingGeneric()
		}
		return tx.AgentReconnectingDetailFmt(detail)
	}
	return tx.AgentReconnectingDetailFmt(sv.retryNotice)
}

func summarizeAgentTurnError(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	host, isLocal := extractCodexErrorURLHost(trimmed)
	statusText := extractCodexErrorHTTPStatus(trimmed)
	if statusText != "" && host != "" {
		if isLocal {
			return tx.AgentErrLocalGatewayStatusFmt(statusText, host)
		}
		return tx.AgentErrUpstreamStatusFmt(statusText, host)
	}
	if isLocal && host != "" {
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "connection refused") ||
			strings.Contains(lower, "econnrefused") ||
			strings.Contains(lower, "connect error") ||
			strings.Contains(lower, "error sending request") ||
			strings.Contains(lower, "connection reset") ||
			strings.Contains(lower, "broken pipe") {
			return tx.AgentErrLocalGatewayUnreachableFmt(host)
		}
	}
	return ""
}

func extractCodexErrorURLHost(s string) (host string, isLocal bool) {
	lower := strings.ToLower(s)
	idx := strings.Index(lower, "http://")
	if idx < 0 {
		idx = strings.Index(lower, "https://")
	}
	if idx < 0 {
		return "", false
	}
	rest := s[idx:]
	end := len(rest)
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case ' ', '\t', '\r', '\n', ',', ';', ')', ']', '"', '\'':
			end = i
			i = len(rest)
		}
	}
	rawURL := strings.TrimRight(rest[:end], ".")
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", false
	}
	hn := strings.ToLower(u.Hostname())
	local := hn == "127.0.0.1" || hn == "localhost" || hn == "::1"
	return u.Host, local
}

func extractCodexErrorHTTPStatus(s string) string {
	lower := strings.ToLower(s)
	for _, marker := range []string{"unexpected status ", "status code ", "http status ", "http "} {
		pos := strings.Index(lower, marker)
		if pos < 0 {
			continue
		}
		after := strings.TrimSpace(s[pos+len(marker):])
		if len(after) < 3 || (after[0] != '4' && after[0] != '5') || after[1] < '0' || after[1] > '9' || after[2] < '0' || after[2] > '9' {
			continue
		}
		end := len(after)
		for i := 3; i < len(after); i++ {
			switch after[i] {
			case ':', ',', ';', '\r', '\n', '(':
				end = i
				i = len(after)
			}
		}
		cand := strings.TrimSpace(after[:end])
		if len(cand) > 40 {
			cand = after[:3]
		}
		return cand
	}
	return ""
}

// renderCodexSessionLoading shows the first-load state while session history is
// being hydrated, including which automatic retry attempt is running.
func (a *app) renderAgentSessionLoading(c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages, sessID string, sv *agentSessionView) {
	label := tx.AgentSessionLoading()
	if sv.hydrateAttempt > 0 {
		label = tx.AgentSessionLoadingRetryFmt(strconv.Itoa(sv.hydrateAttempt+1), strconv.Itoa(agentAttachMaxAttempts))
	}
	ui.Column(c.Key("chat-session-loading-"+sessID)).FillWidth().Padding(48, 16, 24, 16).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(20, 20).Center().Children(func() {
			renderSessionLoadingSprite(c, sessID, 20, c.Theme().Dark, p, a.agentMotionDisabled(c))
		})
		ui.Text(c, label).FontSize(12.5).TextColor(tones.Secondary).TextAlign(ui.Center)
	})
}

func (a *app) renderAgentTurnErrorBanner(c *ui.Context, tones agentTones, p uiPalette, tx locales.Messages, blk *UIBlock, sessID string, sv *agentSessionView) {
	if sv == nil || sv.turnError == "" {
		return
	}
	tone := resolvePillTone("error", p)
	summary := summarizeAgentTurnError(tx, sv.turnError)
	if sv.hydrateError {
		summary = tx.AgentSessionLoadFailed()
	}
	disableMotion := a.pillMotionDisabled(c)
	copied := agentItemCopyState(c, sv, "__turn_error__")
	canRetry := a.agentCanRetryTurnError(blk, sessID, sv)
	blockID := ""
	if blk != nil {
		blockID = blk.ID
	}

	banner := ui.Row(c.Key("turn-error-banner-"+sessID)).FillWidth().MinHeight(36).Padding(8, 10, 8, 12).Gap(10).AlignItems(ui.Start).MinWidth(0)
	if summary == "" {
		banner.AlignItems(ui.Center)
	}
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		glyphWrap := ui.Box(c).Shrink(0)
		if summary != "" {
			glyphWrap.Padding(2, 0, 0, 0)
		}
		glyphWrap.Children(func() {
			renderPillStatusGlyph(c, "turn-err-glyph-"+sessID, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, disableMotion)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			if summary != "" {
				ui.Text(c, summary).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).MinWidth(0)
				ui.Text(c, displayHomeText(sv.turnError)).FontSize(11.5).TextColor(tones.Secondary).MinWidth(0)
			} else {
				ui.Text(c, displayHomeText(sv.turnError)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).MinWidth(0)
			}
			if rawReset := strings.TrimSpace(sv.turnErrorResetAt); rawReset != "" {
				if resetAt, pErr := time.Parse(time.RFC3339, rawReset); pErr == nil {
					if rem := resetAt.Sub(c.Now()); rem > 0 {
						if !c.WindowHidden() {
							if tick := claudeCountdownTickInterval(rem); tick > 0 {
								c.After(tick)
							}
						}
						ui.Text(c, tx.ClaudeRateLimitResetsInFmt(formatAgentWorkDuration(rem.Milliseconds()))).
							FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(p.WarningOnContainer).SingleLine()
					}
				}
			}
		})
		if canRetry {
			retryBtn := ui.ButtonBase(c.Key("turn-err-retry-"+sessID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).
				Label(tx.AgentRetryAction())
			retryBtn.Children(func() {
				ui.Text(c, tx.AgentRetryAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			retryBtn.OnClick(func() { a.agentRetryTurnError(blockID, sessID) })
		}
		renderTurnCopyButton(
			c, tones, p,
			"turn-err-copy-"+sessID, "turn-err-copy-swap-"+sessID,
			tx.AgentCopyError(), tx.AgentCopiedError(), sv.turnError,
			copied, disableMotion, sv, "__turn_error__",
		)
	})
}

func claudeCountdownTickInterval(rem time.Duration) time.Duration {
	if rem <= 0 {
		return 0
	}
	if rem <= time.Hour {
		if rem < time.Second {
			return rem
		}
		return time.Second
	}
	return 15 * time.Second
}

func (a *app) claudePoolCooldownResetAt(blk *UIBlock, pv *agentPaneView, now time.Time) (time.Time, string, bool) {
	if a == nil || blk == nil {
		return time.Time{}, "", false
	}
	if a.effectivePaneEngine(blk, pv) != agentsvc.EngineClaude {
		return time.Time{}, "", false
	}
	sid := a.blockWorkspaceServerID(blk)
	if sid == localServerID {
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = splitServerEntityID(proj.ID)
		}
	}
	snap, has := a.usage.limits[sid]
	if !has || len(snap.Accounts) == 0 {
		return time.Time{}, "", false
	}
	effModel, _, _, _ := a.agentResolvePaneTurnOptions(blk, pv)
	_, _, _, instID := a.agentResolvePaneClaudeExtras(blk, pv)
	instSlug := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(instID)), "claude:")

	var allClaude []usagesvc.ProviderAccountLimits
	var matchedClaude []usagesvc.ProviderAccountLimits
	for _, acc := range snap.Accounts {
		if acc.Driver != usagesvc.ProviderClaude {
			continue
		}
		allClaude = append(allClaude, acc)
		if instSlug != "" && (strings.EqualFold(strings.TrimSpace(acc.AccountKey), instSlug) ||
			strings.EqualFold(strings.TrimSpace(acc.AccountKey), "claude:"+instSlug) ||
			strings.EqualFold(strings.TrimSpace(acc.SourceID), instSlug) ||
			strings.EqualFold(strings.TrimSpace(acc.HubAccountID), instSlug) ||
			strings.EqualFold(strings.TrimSpace(acc.SourceLabel), instSlug)) {
			matchedClaude = append(matchedClaude, acc)
		}
	}
	pool := allClaude
	if len(matchedClaude) > 0 {
		pool = matchedClaude
	}
	if len(pool) == 0 {
		return time.Time{}, "", false
	}
	raw := usagesvc.HubPoolResetAt(pool, effModel, now)
	if raw == "" {
		return time.Time{}, "", false
	}
	resetAt, err := time.Parse(time.RFC3339, raw)
	if err != nil || !resetAt.After(now) {
		return time.Time{}, "", false
	}
	return resetAt, effModel, true
}

func (a *app) renderAgentClaudePoolCooldownBanner(c *ui.Context, tones agentTones, p uiPalette, tx locales.Messages, blk *UIBlock, pv *agentPaneView, sv *agentSessionView) {
	if a == nil || blk == nil {
		return
	}
	// Avoid duplicating the countdown if the turn error banner is already showing a live reset countdown.
	if sv != nil && sv.turnError != "" && strings.TrimSpace(sv.turnErrorResetAt) != "" {
		return
	}
	now := c.Now()
	resetAt, _, ok := a.claudePoolCooldownResetAt(blk, pv, now)
	if !ok {
		return
	}
	rem := resetAt.Sub(now)
	if rem <= 0 {
		return
	}
	if !c.WindowHidden() {
		if tick := claudeCountdownTickInterval(rem); tick > 0 {
			c.After(tick)
		}
	}
	tone := resolvePillTone("warning", p)
	disableMotion := a.pillMotionDisabled(c)
	bannerKey := "claude-pool-cooldown-" + firstNonEmptyString(blk.SessionID, blk.ID)
	banner := ui.Row(c.Key(bannerKey)).FillWidth().MinHeight(34).Padding(7, 12).Gap(9).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 17, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "claude-pool-glyph-"+firstNonEmptyString(blk.SessionID, blk.ID), tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, disableMotion)
		ui.Text(c, tx.ClaudePoolCooldownFmt(formatAgentWorkDuration(rem.Milliseconds()))).
			FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(tone.titleColor).Grow(1).MinWidth(0)
	})
}

type agentTurnSegment struct {
	turnID           string
	userItem         *agentRenderItem
	compactionItem   *agentRenderItem
	traceItems       []*agentRenderItem
	answerItem       *agentRenderItem
	isActive         bool
	isPostAnswerTail bool
}

type agentTimelineGroupKind int

const (
	agentTimelineThinking agentTimelineGroupKind = iota
	agentTimelineTools
	agentTimelineSubagents
	agentTimelineSchedulerEvent
	agentTimelineText
)

type agentTimelineGroup struct {
	kind       agentTimelineGroupKind
	key        string
	items      []*agentRenderItem
	running    bool
	durationMs int64
}

type agentTimelineGroupState struct {
	// override is 0 for automatic (collapsed while running, collapsed when
	// finished), 1 for a user-expanded group, and -1 for a user-collapsed
	// group. The user choice wins until the session is reloaded.
	override     int8
	activeItemID string
	started      time.Time
	nextTick     time.Time
	scroll       *ui.ScrollState
	followPrimed bool
	pinnedBottom bool
}

type agentAnsweredUserInput struct {
	Questions []agentsvc.PendingQuestion
	Answers   map[string][]string
	At        time.Time
	TurnID    string
}

func groupAgentTurnSegments(items []*agentRenderItem, activeTurnID string) []agentTurnSegment {
	var segs []agentTurnSegment
	var curItems []*agentRenderItem
	curTurnID := ""

	itemRunning := func(it *agentRenderItem) bool {
		return it != nil && (!it.Completed || it.Status == "running")
	}
	hasVisibleItems := func(slice []*agentRenderItem) bool {
		for _, it := range slice {
			if it != nil && (itemRunning(it) || agentTraceItemHasBody(it)) {
				return true
			}
		}
		return false
	}

	flush := func() {
		if len(curItems) == 0 {
			return
		}
		var prefix []*agentRenderItem
		emittedAnswer := false
		for idx, it := range curItems {
			isAns := it != nil && it.Kind == "assistant" && it.Phase != "commentary" &&
				(strings.TrimSpace(it.Text) != "" || itemRunning(it) || (!emittedAnswer && idx == len(curItems)-1))
			if isAns {
				segs = append(segs, agentTurnSegment{
					turnID:     curTurnID,
					traceItems: prefix,
					answerItem: it,
				})
				prefix = nil
				emittedAnswer = true
				continue
			}
			prefix = append(prefix, it)
		}
		if !emittedAnswer {
			segs = append(segs, agentTurnSegment{
				turnID:     curTurnID,
				traceItems: curItems,
			})
		} else if hasVisibleItems(prefix) {
			segs = append(segs, agentTurnSegment{
				turnID:           curTurnID,
				traceItems:       prefix,
				isPostAnswerTail: true,
			})
		}
		curItems = nil
		curTurnID = ""
	}

	for _, it := range items {
		if it == nil {
			continue
		}
		if it.Kind == "user" {
			flush()
			segs = append(segs, agentTurnSegment{
				turnID:   it.TurnID,
				userItem: it,
			})
			continue
		}
		if it.Kind == "compaction" {
			flush()
			if len(segs) > 0 {
				prev := &segs[len(segs)-1]
				if prev.compactionItem != nil &&
					!itemRunning(prev.compactionItem) && !itemRunning(it) &&
					(prev.turnID == it.TurnID || prev.turnID == "" || it.TurnID == "") {
					if (prev.compactionItem.CompactedFromTokens == 0 && it.CompactedFromTokens > 0) ||
						(prev.compactionItem.DurationMs == 0 && it.DurationMs > 0) {
						prev.compactionItem = it
					}
					if prev.turnID == "" {
						prev.turnID = it.TurnID
					}
					continue
				}
			}
			segs = append(segs, agentTurnSegment{
				turnID:         it.TurnID,
				compactionItem: it,
			})
			continue
		}
		if len(curItems) > 0 && it.TurnID != "" && curTurnID != "" && it.TurnID != curTurnID {
			flush()
		}
		if curTurnID == "" && it.TurnID != "" {
			curTurnID = it.TurnID
		}
		curItems = append(curItems, it)
	}
	flush()

	if activeTurnID != "" {
		lastActiveIdx := -1
		for i := len(segs) - 1; i >= 0; i-- {
			if segs[i].turnID == activeTurnID {
				lastActiveIdx = i
				break
			}
		}
		switch {
		case lastActiveIdx == -1:
			segs = append(segs, agentTurnSegment{turnID: activeTurnID, isActive: true})
		case segs[lastActiveIdx].userItem != nil:
			trailing := agentTurnSegment{turnID: activeTurnID, isActive: true}
			segs = slices.Insert(segs, lastActiveIdx+1, trailing)
		case segs[lastActiveIdx].compactionItem != nil:
			if !itemRunning(segs[lastActiveIdx].compactionItem) {
				trailing := agentTurnSegment{turnID: activeTurnID, isActive: true}
				segs = slices.Insert(segs, lastActiveIdx+1, trailing)
			} else {
				segs[lastActiveIdx].isActive = true
			}
		default:
			segs[lastActiveIdx].isActive = true
		}
	}

	// OpenAI-compatible / Responses adapters (e.g. DeepSeek) do not always emit
	// phase="final_answer" and can label the final reply as phase="commentary".
	// Once a turn is settled and has no final_answer item, promote a trailing
	// commentary reply out of the collapsed tool trace so the turn does not
	// render as "Worked for …" with blank output below (or lack Copy/Fork on a
	// single-message commentary reply).
	for i := 0; i < len(segs); i++ {
		seg := &segs[i]
		if seg.userItem != nil || seg.compactionItem != nil || seg.answerItem != nil || seg.isActive || seg.isPostAnswerTail {
			continue
		}
		if seg.turnID != "" && seg.turnID == activeTurnID {
			continue
		}
		if seg.turnID != "" {
			skipTurn := false
			for j := range segs {
				if j == i || segs[j].compactionItem != nil || segs[j].turnID != seg.turnID {
					continue
				}
				if segs[j].answerItem != nil || j > i {
					skipTurn = true
					break
				}
			}
			if skipTurn {
				continue
			}
		}
		anyRunning := false
		for _, it := range seg.traceItems {
			if it != nil && itemRunning(it) && !agentItemBackgroundRunning(it) {
				anyRunning = true
				break
			}
		}
		if anyRunning {
			continue
		}
		commIdx := -1
		for k := len(seg.traceItems) - 1; k >= 0; k-- {
			it := seg.traceItems[k]
			if it == nil || !agentTraceItemHasBody(it) || it.Kind == "compaction" {
				continue
			}
			if (it.Kind == "commentary" || (it.Kind == "assistant" && it.Phase == "commentary")) &&
				strings.TrimSpace(it.Text) != "" {
				commIdx = k
			}
			break
		}
		if commIdx < 0 {
			continue
		}
		tail := seg.traceItems[commIdx+1:]
		seg.answerItem = seg.traceItems[commIdx]
		seg.traceItems = seg.traceItems[:commIdx]
		if hasVisibleItems(tail) {
			trailing := agentTurnSegment{
				turnID:           seg.turnID,
				traceItems:       tail,
				isPostAnswerTail: true,
			}
			segs = slices.Insert(segs, i+1, trailing)
			i++
		}
	}
	return segs
}

func agentTraceItemHasBody(it *agentRenderItem) bool {
	switch it.Kind {
	case "thought":
		return strings.TrimSpace(it.ThoughtSummary) != "" || strings.TrimSpace(it.ThoughtText) != ""
	case "commentary", "assistant":
		return strings.TrimSpace(it.Text) != ""
	case "plan":
		return strings.TrimSpace(it.Text) != ""
	case "scheduler_event":
		return !isSuppressedGoalTimelineEvent(it)
	case agentsvc.TurnItemKindExtensionArtifact:
		return it.ArtifactCard != nil
	case agentsvc.TurnItemKindExtensionEvent:
		return it.ExtensionEvent != nil
	case "command", "file_change", "mcp_tool", "web_search", "image_view", "collab", "subagent":
		return true
	default:
		if ok, matched := agentBatch1TraceHasBody(it); matched {
			return ok
		}
		return false
	}
}

func agentIsToolTraceItem(it *agentRenderItem) bool {
	switch it.Kind {
	case "command", "file_change", "mcp_tool", "web_search", "image_view", "plan", "collab", "subagent":
		return true
	default:
		if ok, matched := agentBatch1IsToolItem(it.Kind); matched {
			return ok
		}
		return false
	}
}

func relIfInside(root, target string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "" || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func agentRelPath(projectRoot, target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	cleanTarget := filepath.Clean(target)
	if projectRoot != "" && filepath.IsAbs(cleanTarget) {
		cleanRoot := filepath.Clean(projectRoot)
		if rel, ok := relIfInside(cleanRoot, cleanTarget); ok {
			return rel
		}
		normPrivate := func(p string) string {
			if strings.HasPrefix(p, "/private/") {
				return strings.TrimPrefix(p, "/private")
			}
			return p
		}
		if rel, ok := relIfInside(normPrivate(cleanRoot), normPrivate(cleanTarget)); ok {
			return rel
		}
		if rr, err := filepath.EvalSymlinks(cleanRoot); err == nil {
			if rt, err := filepath.EvalSymlinks(cleanTarget); err == nil {
				if rel, ok := relIfInside(filepath.Clean(rr), filepath.Clean(rt)); ok {
					return rel
				}
			} else if rdir, err := filepath.EvalSymlinks(filepath.Dir(cleanTarget)); err == nil {
				joined := filepath.Join(rdir, filepath.Base(cleanTarget))
				if rel, ok := relIfInside(filepath.Clean(rr), filepath.Clean(joined)); ok {
					return rel
				}
			}
		}
	}
	return displayHomePath(filepath.ToSlash(cleanTarget))
}

func agentBoundedPreviewLines(raw string, head, tail int) []string {
	trimmed := strings.TrimRight(raw, "\r\n")
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	if len(lines) <= head+tail {
		return lines
	}
	out := make([]string, 0, head+1+tail)
	out = append(out, lines[:head]...)
	out = append(out, "…")
	out = append(out, lines[len(lines)-tail:]...)
	return out
}

func agentCleanUnifiedDiff(diff string) string {
	lines := strings.Split(strings.TrimRight(diff, "\r\n"), "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		clean := strings.TrimRight(line, "\r")
		if strings.HasPrefix(clean, "diff --git ") ||
			strings.HasPrefix(clean, "index ") ||
			strings.HasPrefix(clean, "--- ") ||
			strings.HasPrefix(clean, "+++ ") {
			continue
		}
		filtered = append(filtered, clean)
	}
	if n := len(filtered); n > 0 && strings.HasPrefix(filtered[n-1], "Moved to: ") {
		if n == 1 {
			filtered = filtered[:0]
		} else if filtered[n-2] == "" {
			filtered = filtered[:n-2]
		}
	}
	return strings.Join(filtered, "\n")
}

func agentCommandStepTarget(projectRoot string, item *agentRenderItem) (string, string) {
	if item == nil {
		return "", ""
	}
	for _, act := range item.Actions {
		switch act.Kind {
		case "read":
			target := agentRelPath(projectRoot, act.Path)
			if target == "" {
				target = strings.TrimSpace(act.Name)
			}
			if target != "" {
				return "read", target
			}
		case "list_files":
			target := agentRelPath(projectRoot, act.Path)
			if target == "" {
				target = "."
			}
			return "list_files", target
		case "search":
			target := strings.TrimSpace(act.Query)
			if target == "" {
				target = agentRelPath(projectRoot, act.Path)
			}
			if target != "" {
				return "search", target
			}
		}
	}
	if cmd := firstSingleLine(agentsvc.UnwrapShellCommand(item.Command)); cmd != "" {
		return "command", cmd
	}
	return "", ""
}

func agentToolStepMonoTarget(projectRoot string, item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	switch item.Kind {
	case "command":
		_, target := agentCommandStepTarget(projectRoot, item)
		return target
	case "file_change":
		if len(item.Changes) == 1 {
			ch := item.Changes[0]
			return firstNonEmpty(agentRelPath(projectRoot, ch.Path), agentRelPath(projectRoot, ch.MovePath))
		}
	case "mcp_tool":
		if _, isSched := scheduledTaskMCPToolLabel(locales.In(""), item.ToolName, false); isSched {
			return ""
		}
		name := strings.TrimSpace(item.ToolName)
		if item.ToolServer != "" && name != "" {
			return item.ToolServer + "." + name
		}
		return firstNonEmpty(name, strings.TrimSpace(item.ToolServer))
	case "image_view":
		return agentRelPath(projectRoot, item.Query)
	}
	if mono, matched := agentBatch1StepMonoTarget(projectRoot, item); matched {
		return mono
	}
	return ""
}

func agentToolStepLabelParts(tx locales.Messages, projectRoot string, item *agentRenderItem) (string, string) {
	return agentToolStepLabel(tx, projectRoot, item), agentToolStepMonoTarget(projectRoot, item)
}

func (a *app) renderStepInlineMetaSummary(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	projectRoot string, item *agentRenderItem,
) {
	if item == nil {
		return
	}
	ct := a.agentCardColors(t, p, tones)
	switch item.Kind {
	case "command":
		cmdKind, primaryAct := classifyAgentCommandCard(item)
		switch cmdKind {
		case "search":
			if n := countAgentSearchMatches(item.Output); n > 0 {
				ui.Text(c, tx.AgentToolMatchCount(n)).FontSize(10.5).TextColor(tones.Tertiary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
		case "list_files":
			if entries := collectAgentListEntries(item.Output); len(entries) > 0 {
				ui.Text(c, tx.AgentToolItemCount(len(entries))).FontSize(10.5).TextColor(tones.Tertiary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
		case "read":
			_, _, langName, _ := agentReadActionMeta(projectRoot, item, primaryAct)
			if langName != "" {
				renderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Tertiary, langName, false)
			}
		}
	case "plan":
		doneCount, totalCount := agentPlanProgress(strings.TrimSpace(item.Text))
		if totalCount > 0 {
			bg, fg := ct.BadgeBg, tones.Secondary
			if doneCount == totalCount {
				bg, fg = p.SuccessContainer, p.SuccessOnContainer
			}
			renderToolCardBadge(c, bg, ui.Color{}, fg, tx.AgentToolPlanProgress(strconv.Itoa(doneCount), strconv.Itoa(totalCount)), true)
		}
	case "collab":
		if modelName := strings.TrimSpace(item.Query); modelName != "" {
			renderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Tertiary, modelName, false)
		}
	}
}

func agentToolStepLabel(tx locales.Messages, projectRoot string, item *agentRenderItem) string {
	running := !item.Completed || item.Status == "running"
	switch item.Kind {
	case "command":
		actKind, target := agentCommandStepTarget(projectRoot, item)
		background := running && item.Background
		userShell := item.Source == "user_shell" || item.Source == "userShell"
		if userShell && !running && !background {
			if target != "" {
				return tx.AgentToolUserShellFmt(target)
			}
			return tx.AgentToolUserShellDefault()
		}
		switch actKind {
		case "read":
			if background {
				return tx.AgentToolBackgroundReadFile(target)
			}
			if running {
				return tx.AgentToolRunningReadFile(target)
			}
			return tx.AgentToolReadFile(target)
		case "list_files":
			if background {
				return tx.AgentToolBackgroundListFiles(target)
			}
			if running {
				return tx.AgentToolRunningListFiles(target)
			}
			return tx.AgentToolListFiles(target)
		case "search":
			if background {
				return tx.AgentToolBackgroundSearch(target)
			}
			if running {
				return tx.AgentToolRunningSearch(target)
			}
			return tx.AgentToolSearch(target)
		case "command":
			if background {
				return tx.AgentToolBackgroundCommand(target)
			}
			if running {
				return tx.AgentToolRunningCommand(target)
			}
			return tx.AgentToolRunCommand(target)
		}
		if background {
			return tx.AgentToolBackgroundCommandDefault()
		}
		if running {
			return tx.AgentToolRunningCommandDefault()
		}
		return tx.AgentToolCommandDefault()

	case "file_change":
		if len(item.Changes) == 1 {
			ch := item.Changes[0]
			rel := agentRelPath(projectRoot, ch.Path)
			if rel == "" {
				rel = agentRelPath(projectRoot, ch.MovePath)
			}
			if running {
				return tx.AgentToolRunningFileUpdate(rel)
			}
			switch ch.Kind {
			case "add":
				return tx.AgentToolFileAdded(rel)
			case "delete":
				return tx.AgentToolFileDeleted(rel)
			default:
				return tx.AgentToolFileUpdated(rel)
			}
		}
		if running {
			return tx.AgentToolRunningFilesChanged(len(item.Changes))
		}
		return tx.AgentToolFilesChanged(len(item.Changes))

	case "mcp_tool":
		if schedLabel, ok := scheduledTaskMCPToolLabel(tx, item.ToolName, running); ok {
			return schedLabel
		}
		name := strings.TrimSpace(item.ToolName)
		if item.ToolServer != "" && name != "" {
			name = item.ToolServer + "." + name
		} else if name == "" {
			name = strings.TrimSpace(item.ToolServer)
		}
		if name == "" {
			name = "MCP"
		}
		if running {
			return tx.AgentToolRunningMcpCall(name)
		}
		return tx.AgentToolMcpCall(name)

	case "web_search":
		q := firstSingleLine(item.Query)
		switch strings.TrimSpace(item.Source) {
		case "open_page":
			if q != "" {
				if running {
					return tx.AgentToolRunningOpenPageFmt(q)
				}
				return tx.AgentToolOpenPageFmt(q)
			}
			if running {
				return tx.AgentToolRunningOpenPageDefault()
			}
			return tx.AgentToolOpenPageDefault()
		case "find_in_page":
			if q != "" {
				if running {
					return tx.AgentToolRunningFindInPageFmt(q)
				}
				return tx.AgentToolFindInPageFmt(q)
			}
			if running {
				return tx.AgentToolRunningFindInPageDefault()
			}
			return tx.AgentToolFindInPageDefault()
		default:
			if q != "" {
				if running {
					return tx.AgentToolRunningWebSearch(q)
				}
				return tx.AgentToolWebSearch(q)
			}
			if running {
				return tx.AgentToolRunningWebSearchDefault()
			}
			return tx.AgentToolWebSearchDefault()
		}

	case "image_view":
		rel := agentRelPath(projectRoot, item.Query)
		return tx.AgentToolViewImage(rel)

	case "plan":
		if item.Source == "proposed" {
			if running {
				return tx.AgentToolRunningProposedPlan()
			}
			return tx.AgentToolProposedPlan()
		}
		if running {
			return tx.AgentToolRunningPlan()
		}
		return tx.AgentToolPlan()

	case "collab":
		name := strings.TrimSpace(item.ToolName)
		if name == "" {
			name = "subagent"
		}
		return tx.AgentToolSubagent(name)

	case "compaction":
		if running {
			return tx.AgentToolCompacting()
		}
		switch item.Status {
		case "failed":
			return tx.AgentToolCompactFailed()
		case "interrupted":
			return tx.AgentToolCompactInterrupted()
		default:
			return tx.AgentToolCompacted()
		}

	default:
		if lbl, matched := agentBatch1StepLabel(tx, projectRoot, item); matched {
			return lbl
		}
		return tx.AgentThinkingLive()
	}
}

func agentLiveTraceSubtitle(tx locales.Messages, projectRoot string, items []*agentRenderItem) string {
	pick := func(it *agentRenderItem) string {
		switch it.Kind {
		case "thought":
			if s := cleanSummaryLine(it.ThoughtSummary); s != "" {
				return s
			}
			if s := cleanSummaryLine(it.ThoughtText); s != "" {
				return s
			}
			return ""
		case "commentary", "assistant":
			return cleanSummaryLine(it.Text)
		case "plan":
			if s := cleanSummaryLine(it.Text); s != "" {
				return s
			}
			return agentToolStepLabel(tx, projectRoot, it)
		default:
			return agentToolStepLabel(tx, projectRoot, it)
		}
	}

	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if !it.Completed || it.Status == "running" {
			if s := pick(it); s != "" {
				return s
			}
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		if s := pick(items[i]); s != "" {
			return s
		}
	}
	return tx.AgentThinkingLive()
}

// groupAgentDisplayTurns merges segments belonging to one user turn (including
// trace/tool segments, mid-turn steers, out-of-turn wakeup continuations, and
// internal scheduler handoffs) into a single visual turn group, matching
// agentRelayTurnChainFor and agentIsMidTurnSteer.
func groupAgentDisplayTurns(segs []agentTurnSegment) [][]agentTurnSegment {
	var turns [][]agentTurnSegment
	var seenUserTurnIDs map[string]bool
	for _, seg := range segs {
		startsNewTurn := len(turns) == 0
		if !startsNewTurn && seg.userItem != nil && !isInternalSchedulerHandoffPrompt(seg.userItem.Text) {
			if seg.userItem.Phase != "steer" {
				startsNewTurn = true
			} else if seg.turnID != "" && !seenUserTurnIDs[seg.turnID] {
				// A steer that fell back to starting its own TurnID owns a new turn.
				startsNewTurn = true
			}
		}
		if seg.userItem != nil && seg.turnID != "" && !isInternalSchedulerHandoffPrompt(seg.userItem.Text) {
			if seenUserTurnIDs == nil {
				seenUserTurnIDs = make(map[string]bool, 8)
			}
			seenUserTurnIDs[seg.turnID] = true
		}
		if startsNewTurn {
			turns = append(turns, []agentTurnSegment{seg})
			continue
		}
		last := len(turns) - 1
		turns[last] = append(turns[last], seg)
	}
	return turns
}

// agentTerminalAnswerKey returns the last assistant answer in a visual turn.
// A turn may contain several final-answer items when the agent continues after
// a milestone; only that terminal item owns the turn-level footer. While a
// trailing continuation or post-answer trace segment is still actively running,
// suppress the earlier answer's footer so "Ended …" does not flash mid-turn.
func agentTerminalAnswerKey(turn []agentTurnSegment) string {
	for i := len(turn) - 1; i >= 0; i-- {
		seg := turn[i]
		if seg.answerItem != nil {
			return agentItemKey(seg.answerItem)
		}
		if seg.isActive {
			return ""
		}
		for _, it := range seg.traceItems {
			if it != nil && (!it.Completed || it.Status == "running") && !agentItemBackgroundRunning(it) {
				return ""
			}
		}
	}
	return ""
}

func agentTurnContainsID(turn []agentTurnSegment, turnID string) bool {
	if turnID == "" {
		return false
	}
	for _, seg := range turn {
		if seg.turnID == turnID {
			return true
		}
	}
	return false
}

func agentDisplayTurnKey(turn []agentTurnSegment, turnIdx int) string {
	for _, seg := range turn {
		if seg.userItem != nil {
			if k := agentItemKey(seg.userItem); k != "" {
				return "u-" + k
			}
		}
		if seg.turnID != "" {
			return "t-" + seg.turnID
		}
		if seg.compactionItem != nil {
			if k := agentItemKey(seg.compactionItem); k != "" {
				return "c-" + k
			}
		}
		if len(seg.traceItems) > 0 {
			if k := agentItemKey(seg.traceItems[0]); k != "" {
				return "i-" + k
			}
		}
		if seg.answerItem != nil {
			if k := agentItemKey(seg.answerItem); k != "" {
				return "a-" + k
			}
		}
	}
	return "idx-" + strconv.Itoa(turnIdx)
}

func agentSegmentAnswerReady(it *agentRenderItem) bool {
	if it == nil {
		return false
	}
	return strings.TrimSpace(it.Text) != "" || (it.Completed && it.Status != "running")
}

type agentTurnTraceSummary struct {
	anyTraceRunning    bool
	hasExpandableSteps bool
	toolCount          int
	readCount          int
	editCount          int
	traceDurMs         int64
	show               bool
}

func agentAllocateTraceKey(seg agentTurnSegment, curIdx int, seenTraceKeys map[string]int) string {
	traceKey := seg.turnID
	if traceKey == "" && len(seg.traceItems) > 0 {
		traceKey = agentItemKey(seg.traceItems[0])
	}
	if traceKey == "" {
		traceKey = "idx-" + strconv.Itoa(curIdx)
	}
	if count := seenTraceKeys[traceKey]; count > 0 {
		seenTraceKeys[traceKey] = count + 1
		traceKey = traceKey + "-" + strconv.Itoa(count)
	} else {
		seenTraceKeys[traceKey] = 1
	}
	return traceKey
}

func agentDisplayTurnSettled(sv *agentSessionView, turn []agentTurnSegment) bool {
	if sv != nil && (len(sv.traceCompletedAt) > 0 || sv.copiedItemID != "") {
		return false
	}
	for _, seg := range turn {
		if seg.isActive {
			return false
		}
		if seg.userItem != nil {
			it := seg.userItem
			if !it.Completed || it.Status == "running" || it.optimistic {
				return false
			}
			if sv != nil && agentUserMessageMeasureCandidate(it.Text) {
				uKey := agentItemKey(it)
				if !sv.userMsgMeasured[uKey] && (it.ID == "" || !sv.userMsgMeasured[it.ID]) {
					return false
				}
			}
		}
		if seg.compactionItem != nil && (!seg.compactionItem.Completed || seg.compactionItem.Status == "running") {
			return false
		}
		if seg.answerItem != nil && (!seg.answerItem.Completed || seg.answerItem.Status == "running") {
			return false
		}
		for _, it := range seg.traceItems {
			if it != nil && (!it.Completed || it.Status == "running") {
				return false
			}
		}
	}
	return true
}

func agentAdvanceCollapsedTurnBookkeeping(sv *agentSessionView, turn []agentTurnSegment, seenTraceKeys map[string]int, segIdx *int, seenAnswered map[string]bool) {
	for _, seg := range turn {
		curIdx := *segIdx
		*segIdx = curIdx + 1
		if seg.userItem != nil || seg.compactionItem != nil {
			continue
		}
		_ = agentAllocateTraceKey(seg, curIdx, seenTraceKeys)
		if sv != nil && len(sv.answeredUserInputs) > 0 {
			for id, rec := range sv.answeredUserInputs {
				if seenAnswered[id] {
					continue
				}
				if seg.turnID == "" || rec.TurnID == seg.turnID {
					seenAnswered[id] = true
				}
			}
		}
	}
}

func (sv *agentSessionView) cachedDisplayTurnsFor(activeTurnID string, resource *agentsvc.ResourceProtection) [][]agentTurnSegment {
	if sv == nil {
		return nil
	}
	diagnosis := currentAgentResourceDiagnosis(resource)
	first, last := agentItemsBoundary(sv.items)
	if sv.cachedTurnsSeq == sv.contentSeq &&
		sv.cachedTurnsLen == len(sv.items) &&
		sv.cachedTurnsFirst == first &&
		sv.cachedTurnsLast == last &&
		sv.cachedTurnsActiveID == activeTurnID &&
		sv.cachedResourceDiagnosis == diagnosis &&
		sv.cachedDisplayTurns != nil {
		return sv.cachedDisplayTurns
	}
	items := projectResourceDiagnosticAnswers(sv.projectRyugiReviews(), diagnosis)
	turns := groupAgentDisplayTurns(groupAgentTurnSegments(items, activeTurnID))
	labels := make([]string, len(turns))
	for i, turn := range turns {
		labels[i] = agentDisplayTurnPreviewLabel(turn)
	}
	sv.cachedTurnsSeq = sv.contentSeq
	sv.cachedTurnsLen = len(sv.items)
	sv.cachedTurnsFirst = first
	sv.cachedTurnsLast = last
	sv.cachedTurnsActiveID = activeTurnID
	sv.cachedResourceDiagnosis = diagnosis
	sv.cachedDisplayTurns = turns
	sv.cachedTurnLabels = labels
	return turns
}

func (sv *agentSessionView) ensureTraceCache(activeTurnID string) {
	if sv == nil {
		return
	}
	first, last := agentItemsBoundary(sv.items)
	if sv.cachedTraceSeq == sv.contentSeq &&
		sv.cachedTraceLen == len(sv.items) &&
		sv.cachedTraceFirst == first &&
		sv.cachedTraceLast == last &&
		sv.cachedTraceActiveID == activeTurnID &&
		sv.cachedTraceStatus == sv.status &&
		sv.cachedTraceSummary != nil {
		return
	}
	sv.cachedTraceSeq = sv.contentSeq
	sv.cachedTraceLen = len(sv.items)
	sv.cachedTraceFirst = first
	sv.cachedTraceLast = last
	sv.cachedTraceActiveID = activeTurnID
	sv.cachedTraceStatus = sv.status
	if sv.cachedTraceSummary == nil {
		sv.cachedTraceSummary = make(map[string]agentTurnTraceSummary, 32)
		sv.cachedTraceGroups = make(map[string][]agentTimelineGroup, 32)
	} else {
		clear(sv.cachedTraceSummary)
		clear(sv.cachedTraceGroups)
	}
}

func (sv *agentSessionView) cachedTraceSummaryFor(traceKey string, seg agentTurnSegment, activeTurnID string) agentTurnTraceSummary {
	if sv == nil || seg.isActive {
		return analyzeAgentTurnTrace(sv, seg)
	}
	sv.ensureTraceCache(activeTurnID)
	if sum, ok := sv.cachedTraceSummary[traceKey]; ok {
		return sum
	}
	sum := analyzeAgentTurnTrace(sv, seg)
	if !sum.anyTraceRunning {
		sv.cachedTraceSummary[traceKey] = sum
	}
	return sum
}

func (sv *agentSessionView) cachedTimelineGroupsFor(traceKey string, seg agentTurnSegment) []agentTimelineGroup {
	normalize := func(groups []agentTimelineGroup) []agentTimelineGroup {
		if agentSegmentAnswerReady(seg.answerItem) {
			for i := range groups {
				switch groups[i].kind {
				case agentTimelineThinking:
					groups[i].running = false
				case agentTimelineTools:
					stillRunning := false
					for _, it := range groups[i].items {
						if it != nil && it.Kind != "thought" && (!it.Completed || it.Status == "running") {
							stillRunning = true
							break
						}
					}
					groups[i].running = stillRunning
				case agentTimelineSubagents:
					stillRunning := false
					for _, it := range groups[i].items {
						if it != nil && (agentsvc.IsSubagentActiveStatus(it.Status) || !it.Completed) {
							stillRunning = true
							break
						}
					}
					groups[i].running = stillRunning
				}
			}
		}
		return groups
	}
	if sv == nil || seg.isActive {
		return normalize(buildAgentTimelineGroups(seg.traceItems))
	}
	if sv.cachedTraceSeq == sv.contentSeq && sv.cachedTraceLen == len(sv.items) && sv.cachedTraceGroups != nil {
		if cached, ok := sv.cachedTraceGroups[traceKey]; ok {
			return cached
		}
	}
	groups := normalize(buildAgentTimelineGroups(seg.traceItems))
	settled := agentSegmentAnswerReady(seg.answerItem)
	if !settled {
		settled = true
		for _, g := range groups {
			if g.running {
				settled = false
				break
			}
		}
	}
	if settled && sv.cachedTraceSeq == sv.contentSeq && sv.cachedTraceGroups != nil {
		sv.cachedTraceGroups[traceKey] = groups
	}
	return groups
}

func analyzeAgentTurnTrace(sv *agentSessionView, seg agentTurnSegment) agentTurnTraceSummary {
	answerReady := agentSegmentAnswerReady(seg.answerItem)
	sum := agentTurnTraceSummary{
		anyTraceRunning: seg.isActive && !answerReady,
	}
	for _, it := range seg.traceItems {
		// Background commands keep running after their turn; they must not keep
		// the whole trace in its live layout once the turn has settled.
		itemRunning := (!it.Completed || it.Status == "running") &&
			!(answerReady && it.Kind == "thought") &&
			!agentItemBackgroundRunning(it)
		if itemRunning {
			sum.anyTraceRunning = true
		}
		if it.DurationMs > 0 {
			sum.traceDurMs += it.DurationMs
		}
		if agentIsToolTraceItem(it) {
			sum.toolCount++
		}
		for _, act := range it.Actions {
			if act.Kind == "read" {
				sum.readCount++
			}
		}
		if it.Kind == "file_change" {
			sum.editCount += len(it.Changes)
		}
		if agentTraceItemHasBody(it) {
			sum.hasExpandableSteps = true
		}
	}
	if sum.traceDurMs <= 0 && !sum.anyTraceRunning && len(seg.traceItems) > 0 && seg.turnID != "" && sv != nil {
		// A steered turn spans several trace segments; its total duration can
		// never stand in for one segment's working time.
		if !seg.isPostAnswerTail && !agentTurnHasMidTurnSteer(sv, seg.turnID) {
			sum.traceDurMs = sv.turnDurationMs[seg.turnID]
		}
	}
	sum.show = sum.anyTraceRunning || sum.hasExpandableSteps || sum.traceDurMs > 0
	return sum
}

// codexBackgroundRunningItems lists commands still running after their tool
// step. A settled trace shows them below its summary so they stay visible
// without expanding the whole disclosure.
func agentBackgroundRunningItems(items []*agentRenderItem) []*agentRenderItem {
	var out []*agentRenderItem
	for _, it := range items {
		if it != nil && it.Kind != "subagent" && agentItemBackgroundRunning(it) {
			out = append(out, it)
		}
	}
	return out
}

func agentTurnHasFinalAnswer(sv *agentSessionView, turnID string) bool {
	if sv == nil || turnID == "" {
		return false
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		return sv.turnHasFinalCache[turnID]
	}
	for _, it := range sv.items {
		if it != nil && it.TurnID == turnID && it.Kind == "assistant" && it.Phase != "commentary" && strings.TrimSpace(it.Text) != "" {
			return true
		}
	}
	return false
}

// codexCollapsedDeliverableItems returns completed deliverable steps that must
// remain directly visible beneath a collapsed "Worked for" summary instead of
// disappearing into the trace disclosure.
func agentCollapsedDeliverableItems(sv *agentSessionView, seg agentTurnSegment) []*agentRenderItem {
	var out []*agentRenderItem
	allowProposedPlan := seg.answerItem == nil && !agentTurnHasFinalAnswer(sv, seg.turnID)
	for _, it := range seg.traceItems {
		if it == nil || agentItemBackgroundRunning(it) {
			continue
		}
		running := !it.Completed || it.Status == "running"
		if running {
			continue
		}
		switch it.Kind {
		case "image_gen":
			if len(it.Media) > 0 || strings.TrimSpace(it.Output) != "" {
				out = append(out, it)
			}
		case "review_exited":
			if agentTraceItemHasBody(it) {
				out = append(out, it)
			}
		case "command":
			if it.Source == "user_shell" || it.Source == "userShell" {
				out = append(out, it)
			}
		case "plan":
			if allowProposedPlan && it.Source == "proposed" && strings.TrimSpace(it.Text) != "" {
				out = append(out, it)
			}
		}
	}
	return out
}

func agentTraceSummaryLabel(tx locales.Messages, items []*agentRenderItem) string {
	readCount, editCount, toolCount := 0, 0, 0
	for _, it := range items {
		if it == nil {
			continue
		}
		if agentIsToolTraceItem(it) {
			toolCount++
		}
		for _, act := range it.Actions {
			if act.Kind == "read" {
				readCount++
			}
		}
		if it.Kind == "file_change" {
			if n := len(it.Changes); n > 0 {
				editCount += n
			} else {
				editCount++
			}
		}
	}
	summary := ""
	switch {
	case readCount > 0 && editCount > 0:
		summary = tx.AgentTraceReadEdited(readCount, editCount)
	case readCount > 0:
		summary = tx.AgentTraceReadOnly(readCount)
	case editCount > 0:
		summary = tx.AgentTraceEditedOnly(editCount)
	}
	if toolCount > 0 {
		if summary != "" {
			summary += " "
		}
		summary += tx.AgentTraceSteps(toolCount)
	}
	return strings.TrimSpace(summary)
}

// buildCodexTimelineGroups groups contiguous thought and tool items between
// commentary/assistant prose into a single collapsible work block (emitting a
// thinking block when no tools occurred in that span), so short intermediate
// thoughts never split a multi-step tool phase into noisy alternating rows.
func buildAgentTimelineGroups(items []*agentRenderItem) []agentTimelineGroup {
	var groups []agentTimelineGroup
	var span []*agentRenderItem
	var subagentSpan []*agentRenderItem
	flushSubagents := func() {
		if len(subagentSpan) == 0 {
			return
		}
		batch := make([]*agentRenderItem, len(subagentSpan))
		copy(batch, subagentSpan)
		running := false
		var minStart, maxEnd, maxDur int64
		for _, it := range batch {
			if agentsvc.IsSubagentActiveStatus(it.Status) || !it.Completed {
				running = true
			}
			if it.StartedAtMs > 0 && (minStart == 0 || it.StartedAtMs < minStart) {
				minStart = it.StartedAtMs
			}
			if it.CompletedAtMs > maxEnd {
				maxEnd = it.CompletedAtMs
			}
			if it.DurationMs > maxDur {
				maxDur = it.DurationMs
			}
		}
		durMs := maxDur
		if minStart > 0 && maxEnd > minStart {
			durMs = maxEnd - minStart
		}
		groups = append(groups, agentTimelineGroup{
			kind:       agentTimelineSubagents,
			key:        agentItemKey(batch[0]),
			items:      batch,
			running:    running,
			durationMs: durMs,
		})
		subagentSpan = subagentSpan[:0]
	}
	flushSpan := func() {
		if len(span) == 0 {
			return
		}
		toolCount := 0
		running := false
		var durationMs int64
		for _, it := range span {
			if it.Kind != "thought" {
				toolCount++
			}
			if !it.Completed || it.Status == "running" {
				running = true
			}
			if it.DurationMs > 0 {
				durationMs += it.DurationMs
			}
		}
		kind := agentTimelineThinking
		if toolCount > 0 {
			kind = agentTimelineTools
		}
		batch := make([]*agentRenderItem, len(span))
		copy(batch, span)
		groups = append(groups, agentTimelineGroup{
			kind:       kind,
			key:        agentItemKey(batch[0]),
			items:      batch,
			running:    running,
			durationMs: durationMs,
		})
		span = span[:0]
	}
	appendText := func(it *agentRenderItem) {
		flushSpan()
		flushSubagents()
		groups = append(groups, agentTimelineGroup{
			kind:       agentTimelineText,
			key:        agentItemKey(it),
			items:      []*agentRenderItem{it},
			running:    !it.Completed || it.Status == "running",
			durationMs: it.DurationMs,
		})
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		switch it.Kind {
		case "thought":
			if strings.TrimSpace(it.ThoughtSummary) == "" && strings.TrimSpace(it.ThoughtText) == "" {
				continue
			}
			flushSubagents()
			span = append(span, it)
		case "commentary", "assistant":
			if strings.TrimSpace(it.Text) == "" {
				continue
			}
			appendText(it)
		case "subagent":
			flushSpan()
			subagentSpan = append(subagentSpan, it)
		case "scheduler_event":
			if isSuppressedGoalTimelineEvent(it) {
				continue
			}
			flushSpan()
			flushSubagents()
			groups = append(groups, agentTimelineGroup{
				kind:       agentTimelineSchedulerEvent,
				key:        agentItemKey(it),
				items:      []*agentRenderItem{it},
				running:    false,
				durationMs: it.DurationMs,
			})
		case agentsvc.TurnItemKindExtensionArtifact, agentsvc.TurnItemKindExtensionEvent:
			flushSpan()
			flushSubagents()
			groups = append(groups, agentTimelineGroup{
				kind:       agentTimelineSchedulerEvent,
				key:        agentItemKey(it),
				items:      []*agentRenderItem{it},
				running:    false,
				durationMs: it.DurationMs,
			})
		case "user_input", "userInput":
			// The answered question card is the canonical representation; the
			// raw tool item may contain a secret answer and must never render.
			continue
		default:
			if agentIsToolTraceItem(it) {
				flushSubagents()
				span = append(span, it)
			} else if strings.TrimSpace(it.Text) != "" {
				appendText(it)
			}
		}
	}
	flushSpan()
	flushSubagents()
	// Thinking can only be live at the head of the turn, and only a later step
	// that has itself finished proves the model moved past it. At that point a
	// still-running thought means its item_completed notification was lost, so
	// the row must not keep spinning mid-timeline. A tool that is still running
	// inside such a group keeps its own live state.
	completedLater := func(from int) bool {
		for j := from + 1; j < len(groups); j++ {
			done := true
			for _, it := range groups[j].items {
				if !it.Completed || it.Status == "running" {
					done = false
					break
				}
			}
			if done {
				return true
			}
		}
		return false
	}
	for i := 0; i < len(groups)-1; i++ {
		if !groups[i].running || !completedLater(i) {
			continue
		}
		liveTool := false
		for _, it := range groups[i].items {
			if it.Kind == "thought" {
				continue
			}
			if !it.Completed || it.Status == "running" {
				liveTool = true
				break
			}
		}
		if !liveTool {
			groups[i].running = false
		}
	}
	return groups
}

func (sv *agentSessionView) timelineGroupState(key string) *agentTimelineGroupState {
	if sv.timelineGroups == nil {
		sv.timelineGroups = make(map[string]*agentTimelineGroupState)
	}
	gs := sv.timelineGroups[key]
	if gs == nil {
		gs = &agentTimelineGroupState{}
		sv.timelineGroups[key] = gs
	}
	return gs
}

func agentResolveGroupExpanded(gs *agentTimelineGroupState, forceOpen bool) bool {
	if gs != nil && gs.override != 0 {
		return gs.override > 0
	}
	return forceOpen
}

func agentThoughtLivePreview(items []*agentRenderItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it == nil {
			continue
		}
		src := strings.TrimSpace(it.ThoughtSummary)
		if src == "" {
			src = strings.TrimSpace(it.ThoughtText)
		}
		if src == "" {
			continue
		}
		lines := strings.Split(src, "\n")
		for j := len(lines) - 1; j >= 0; j-- {
			if cleaned := cleanSummaryLine(lines[j]); cleaned != "" {
				return cleaned
			}
		}
	}
	return ""
}

func agentThoughtGroupBody(items []*agentRenderItem) string {
	var b strings.Builder
	for _, it := range items {
		if it == nil {
			continue
		}
		sum := strings.TrimSpace(it.ThoughtSummary)
		txt := strings.TrimSpace(it.ThoughtText)
		body := txt
		if body == "" {
			body = sum
		} else if sum != "" && sum != txt && !strings.Contains(txt, sum) {
			body = sum + "\n\n" + txt
		}
		if body == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(body)
	}
	return b.String()
}

func agentToolGroupCounts(items []*agentRenderItem) (reads, commands, edits int) {
	seenRead := make(map[string]bool)
	seenEdit := make(map[string]bool)
	for _, it := range items {
		if it == nil || it.Kind == "thought" || !agentIsToolTraceItem(it) {
			continue
		}
		switch it.Kind {
		case "command":
			readLike := false
			for _, act := range it.Actions {
				switch act.Kind {
				case "read":
					readLike = true
					if p := strings.TrimSpace(act.Path); p != "" {
						if !seenRead["r:"+p] {
							seenRead["r:"+p] = true
							reads++
						}
					} else {
						reads++
					}
				case "list_files":
					readLike = true
					if p := strings.TrimSpace(act.Path); p != "" {
						if !seenRead["d:"+p] {
							seenRead["d:"+p] = true
							reads++
						}
					} else {
						reads++
					}
				case "search":
					readLike = true
					reads++
				}
			}
			if !readLike {
				commands++
			}
		case "file_change":
			if len(it.Changes) > 0 {
				for _, ch := range it.Changes {
					p := strings.TrimSpace(ch.Path)
					if p == "" {
						p = strings.TrimSpace(ch.MovePath)
					}
					if p != "" {
						if !seenEdit[p] {
							seenEdit[p] = true
							edits++
						}
					} else {
						edits++
					}
				}
			} else {
				edits++
			}
		case "image_view":
			if q := strings.TrimSpace(it.Query); q != "" {
				if !seenRead["i:"+q] {
					seenRead["i:"+q] = true
					reads++
				}
			} else {
				reads++
			}
		default:
			reads++
		}
	}
	return reads, commands, edits
}

func agentToolGroupSummary(tx locales.Messages, projectRoot string, items []*agentRenderItem) string {
	reads, commands, edits := agentToolGroupCounts(items)
	var parts []string
	if reads > 0 {
		parts = append(parts, tx.AgentGroupExplored(reads))
	}
	if commands > 0 {
		parts = append(parts, tx.AgentGroupRan(commands))
	}
	if edits > 0 {
		parts = append(parts, tx.AgentGroupEdited(edits))
	}
	if len(parts) == 0 {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] != nil && items[i].Kind != "thought" {
				return agentToolStepLabel(tx, projectRoot, items[i])
			}
		}
		return tx.AgentThinkingLive()
	}
	return agentUpperFirst(strings.Join(parts, ", "))
}

func agentUpperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r)
}

func renderAgentDisclosureRail(c *ui.Context, tones agentTones) {
	ui.Box(c).Absolute().Left(6).Top(2).Bottom(4).Width(1).
		Background(tones.CardBorder).IgnoreInput(true).AccessHidden(true)
}

func agentTraceStatusGutter(c *ui.Context) ui.Element {
	// The row's 6pt left padding leaves 3pt between this slot and the label.
	return ui.Box(c.Key("trace-status")).Absolute().Left(-9).Top(0).Bottom(0).
		Width(12).Center().IgnoreInput(true).AccessHidden(true)
}

func (a *app) agentBlockSessionID(blockID string) string {
	if a == nil || blockID == "" {
		return ""
	}
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		return blk.SessionID
	}
	return ""
}

func agentTimelineLoaderSize(traceFont float32) float32 {
	if traceFont <= 14.5 {
		return 15.5
	}
	return max(float32(15.5), float32(math.Round(float64(traceFont*1.12)*2)/2))
}

func renderAgentTimelineLoader(c *ui.Context, sessionID string, traceFont float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return renderSessionLoadingSprite(c, sessionID, agentTimelineLoaderSize(traceFont), dark, p, disableMotion).
		Margin(0, 3, 0, 0)
}

// renderCodexTurnTrace renders one turn's trace as compact single-line rows
// while running (avoiding auto-expand/collapse height swings), then settles
// smoothly into a "Worked for" summary once the final answer begins.
func (a *app) renderAgentTurnTrace(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, pv *agentPaneView, blockID string, sessionID string, sv *agentSessionView, projectRoot, traceKey string, seg agentTurnSegment, sum agentTurnTraceSummary) {
	groups := sv.cachedTimelineGroupsFor(traceKey, seg)
	running := sum.anyTraceRunning
	forceGroupsOpen := sv.expandedThoughts[traceKey]
	workedExpanded := sv.workedFor[traceKey] || forceGroupsOpen
	traceFont := a.scaledDocFont(13.5)
	a.recordAgentTraceRenderDiag(sessionID, sv, traceKey, seg, groups, workedExpanded, running, sum)
	if len(groups) == 0 {
		if running {
			if sv.traceWasRunning == nil {
				sv.traceWasRunning = make(map[string]bool)
			}
			sv.traceWasRunning[traceKey] = true
			disableMotion := a.agentMotionDisabled(c)
			liveCol := agentTraceLabelColor(t.Dark, p, false)
			ui.Row(c.Key("trace-live-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
				MinHeight(workspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				renderAgentTimelineLoader(c, firstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
				renderAgentMorphLabel(c, "trace-live-label-"+traceKey, tx.AgentWorkingLive(), traceFont, liveCol,
					agentShimmerStyle(t.Dark, p, liveCol, true, disableMotion)).Shrink(1)
			})
		}
		return
	}
	disableMotion := a.agentMotionDisabled(c)
	glintProg := float32(0)
	if running {
		if sv.traceWasRunning == nil {
			sv.traceWasRunning = make(map[string]bool)
		}
		sv.traceWasRunning[traceKey] = true
		if sv.traceCompletedAt != nil {
			delete(sv.traceCompletedAt, traceKey)
		}
	} else {
		if sv.traceWasRunning[traceKey] {
			sv.traceWasRunning[traceKey] = false
			// Preserve the user's manual expand choice across the live -> settled
			// transition so finishing a turn never slams shut a trace being read.
			if !sv.traceAutoInherited[traceKey] && !sv.workedFor[traceKey] {
				userExpandedLive := false
				if sv.timelineGroups != nil {
					if eph := sv.timelineGroups[traceKey+":ephemeral"]; eph != nil && eph.override > 0 {
						userExpandedLive = true
					}
					if !userExpandedLive {
						for _, g := range groups {
							if gs := sv.timelineGroups[traceKey+":think:"+g.key]; gs != nil && gs.override > 0 {
								userExpandedLive = true
								break
							}
						}
					}
				}
				if !userExpandedLive {
					for _, it := range seg.traceItems {
						if it != nil && sv.isToolExpanded(it) {
							userExpandedLive = true
							break
						}
					}
				}
				if userExpandedLive {
					if sv.workedFor == nil {
						sv.workedFor = make(map[string]bool)
					}
					if sv.traceAutoInherited == nil {
						sv.traceAutoInherited = make(map[string]bool)
					}
					sv.workedFor[traceKey] = true
					sv.traceAutoInherited[traceKey] = true
					workedExpanded = true
				}
			}
			if !disableMotion {
				if sv.traceCompletedAt == nil {
					sv.traceCompletedAt = make(map[string]time.Time)
				}
				sv.traceCompletedAt[traceKey] = c.Now()
			}
		}
		if !disableMotion {
			if doneAt, ok := sv.traceCompletedAt[traceKey]; ok {
				elapsed := c.Now().Sub(doneAt)
				if elapsed >= 0 && elapsed < 240*time.Millisecond {
					glintProg = 1 - float32(elapsed)/float32(240*time.Millisecond)
					c.AnimationFrame()
				} else {
					delete(sv.traceCompletedAt, traceKey)
				}
			}
		} else if sv.traceCompletedAt != nil {
			delete(sv.traceCompletedAt, traceKey)
		}
	}
	col := ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0)

	if running {
		if a.prefs.Developer.MinimalStream && !forceGroupsOpen {
			col.Jump("worked-open-"+traceKey, 0)
			col.Children(func() {
				a.renderAgentMinimalRunningTrace(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, seg, sum, groups)
			})
			return
		}
		// Prime worked-open at 1 while live trace rows are visible so settling
		// into "Worked for" glides cleanly instead of imploding in 1 frame.
		col.Jump("worked-open-"+traceKey, 1)
		anyGroupRunning := false
		anyGroupExpanded := forceGroupsOpen
		for _, g := range groups {
			if g.running {
				anyGroupRunning = true
			}
			if !anyGroupExpanded && sv.timelineGroups != nil {
				if gs := sv.timelineGroups[traceKey+":think:"+g.key]; gs != nil && gs.override > 0 {
					anyGroupExpanded = true
				}
			}
			if !anyGroupExpanded {
				for _, it := range g.items {
					if it != nil && sv.isToolExpanded(it) {
						anyGroupExpanded = true
						break
					}
				}
			}
		}
		col.Children(func() {
			a.renderAgentTimelineGroups(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, groups, forceGroupsOpen, false, 0)
			if !anyGroupRunning && anyGroupExpanded {
				workCol := agentTraceLabelColor(t.Dark, p, false)
				ui.Row(c.Key("trace-post-work-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
					MinHeight(workspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
					renderAgentTimelineLoader(c, firstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
					renderAgentMorphLabel(c, "trace-post-work-label-"+traceKey, tx.AgentWorkingLive(), traceFont, workCol,
						agentShimmerStyle(t.Dark, p, workCol, true, disableMotion)).Shrink(1)
				})
			}
		})
		return
	}

	// A single thinking block is already the right disclosure level; it does
	// not need a "Worked for" wrapper above it.
	if len(groups) == 1 && groups[0].kind == agentTimelineThinking {
		if groups[0].durationMs <= 0 {
			groups[0].durationMs = sum.traceDurMs
		}
		col.Children(func() {
			a.renderAgentTimelineGroups(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	// Commentary is normal prose, not a disclosure; never hide it behind a
	// "Worked for" row.
	onlyText := true
	for _, g := range groups {
		if g.kind != agentTimelineText {
			onlyText = false
			break
		}
	}
	if onlyText {
		col.Children(func() {
			a.renderAgentTimelineGroups(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	// Scheduler events (phase handoffs, soft-gate escalations, hot promotions,
	// failover switches, budget updates) must stay strictly interleaved in
	// chronological order with thoughts, tools, and messages.
	hasSchedulerEvent := false
	for _, g := range groups {
		if g.kind == agentTimelineSchedulerEvent {
			hasSchedulerEvent = true
			break
		}
	}
	if hasSchedulerEvent {
		col.Children(func() {
			a.renderAgentTimelineGroups(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	// A lone tool with no thinking or commentary is its own row, exactly like
	// the source timeline: no extra group header.
	if len(groups) == 1 && groups[0].kind == agentTimelineTools && len(groups[0].items) == 1 && !workedExpanded {
		col.Children(func() {
			a.renderAgentTimelineGroups(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, groups, false, false, glintProg)
		})
		return
	}
	onlySubagents := true
	for _, g := range groups {
		if g.kind != agentTimelineSubagents {
			onlySubagents = false
			break
		}
	}
	if onlySubagents {
		col.Children(func() {
			a.renderAgentTimelineGroups(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, groups, false, false, glintProg)
		})
		return
	}

	workedGroups := groups
	var standaloneSubagents []agentTimelineGroup
	var nonSubagent []agentTimelineGroup
	for _, g := range workedGroups {
		if g.kind == agentTimelineSubagents {
			standaloneSubagents = append(standaloneSubagents, g)
		} else {
			nonSubagent = append(nonSubagent, g)
		}
	}
	if len(standaloneSubagents) > 0 && len(nonSubagent) > 0 {
		workedGroups = nonSubagent
	} else {
		standaloneSubagents = nil
	}

	var standaloneRichGroups []agentTimelineGroup
	if a.prefs.Developer.MinimalStream {
		var nonRich []agentTimelineGroup
		for _, g := range workedGroups {
			if g.kind == agentTimelineText && len(g.items) > 0 && agentIsRichCommentary(g.items[0].Text) {
				standaloneRichGroups = append(standaloneRichGroups, g)
			} else {
				nonRich = append(nonRich, g)
			}
		}
		if len(standaloneRichGroups) > 0 && len(nonRich) > 0 {
			workedGroups = nonRich
		} else {
			standaloneRichGroups = nil
		}
	}

	duration := sum.traceDurMs
	if duration <= 0 {
		for _, g := range groups {
			duration += g.durationMs
		}
	}
	if liveMs := sv.traceLiveElapsedMs[traceKey]; liveMs > duration {
		duration = liveMs
	}
	answerStreaming := seg.answerItem != nil && (!seg.answerItem.Completed || seg.answerItem.Status == "running")
	label := agentToolGroupSummary(tx, projectRoot, seg.traceItems)
	if !answerStreaming && duration > 0 {
		label = tx.AgentWorkedFor(formatAgentWorkDuration(duration))
	}
	bodyProg := a.agentProgress(col, "worked-open-"+traceKey, workedExpanded, c)
	if pv != nil && ((workedExpanded && bodyProg < 0.999) || (!workedExpanded && bodyProg > 0.005)) {
		pv.disclosureAnimating = true
	}
	col.Children(func() {
		ui.Column(c.Key("worked-disclosure-" + traceKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
			accessLabel := agentTraceSummaryLabel(tx, seg.traceItems)
			if accessLabel == "" {
				accessLabel = label
			}
			ui.Row(c.Key("worked-for-wrap-" + traceKey)).FillWidth().MinWidth(0).Children(func() {
				row := ui.ButtonBase(c.Key("worked-for-"+traceKey)).MaxWidthPercent(100).MinHeight(workspaceControlSize(c, 26)).
					Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
					MinWidth(0).Shrink(1).Label(accessLabel)
				trackAgentDisclosureAnchor(pv, "worked:"+traceKey, row)
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					activeRow := row.Hovered() || row.Pressed()
					labelCol := agentTraceLabelColor(t.Dark, p, activeRow)
					chevCol := agentTraceMetaColor(t.Dark, p, activeRow)
					renderAgentMorphLabel(c, "worked-label-"+traceKey, label, traceFont, labelCol,
						agentLabelStyle{DisableMotion: disableMotion}).Shrink(1)
					renderAgentTraceChevron(c, bodyProg*90, chevCol)
				})
				row.OnClick(func() {
					next := !workedExpanded
					armAgentDisclosureAnchor(pv, "worked:"+traceKey, row, disableMotion)
					if pv != nil && pv.scroll.MaxY > 2 {
						pv.pinnedBottom = false
					}
					if sv.workedFor == nil {
						sv.workedFor = make(map[string]bool)
					}
					sv.workedFor[traceKey] = next
					if next {
						sv.disclosureExpandSeq++
					} else if pv != nil && pv.holdScrollFrames < 2 {
						pv.holdScrollFrames = 2
					}
				})
			})

			if workedExpanded || bodyProg > 0.005 {
				clip := ui.Column(c.Key("worked-clip-" + traceKey)).FillWidth().MinWidth(0).Shrink(0)
				var inner ui.Element
				clip.Children(func() {
					inner = ui.Column(c.Key("worked-body-"+traceKey)).FillWidth().MinWidth(0).Shrink(0).
						Padding(3, 0, 4, 16).Gap(2)
					inner.Translate(0, (1-bodyProg)*-4)
					inner.Opacity(max(0, min(1, bodyProg)))
					inner.Children(func() {
						a.renderAgentTimelineGroups(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, workedGroups, forceGroupsOpen, true, 0)
					})
				})
				if bodyProg < 0.999 {
					clip.ClipY().Height(max(0, bodyProg) * inner.LayoutBounds().H).IgnoreInput(!workedExpanded)
				}
			}
		})

		// Background commands and standalone deliverable items (generated images,
		// review exit summaries, user /! shell commands, and proposed plans in
		// plan-only turns) stay visible under the collapsed summary instead of
		// vanishing inside the disclosure.
		if !workedExpanded && bodyProg <= 0.005 {
			bg := agentBackgroundRunningItems(seg.traceItems)
			deliv := agentCollapsedDeliverableItems(sv, seg)
			if len(bg) > 0 || len(deliv) > 0 {
				mdOpts := a.agentTraceMarkdownOptions(c, t, p, tones, pv, blockID, projectRoot, tx)
				for _, it := range bg {
					a.renderAgentTraceToolStep(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, it, 0, true)
				}
				for _, it := range deliv {
					a.renderAgentTraceToolStep(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, it, 0, true)
				}
			}
		}

		for _, sg := range standaloneSubagents {
			a.renderAgentTimelineGroup(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, sg, false, false, 0)
		}
		for _, rg := range standaloneRichGroups {
			a.renderAgentTimelineGroup(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, rg, false, false, 0)
		}
	})
}

func agentIsMarkdownHeadingLine(line string) bool {
	hashes := 0
	for hashes < len(line) && line[hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 || hashes >= len(line) {
		return false
	}
	if line[hashes] != ' ' && line[hashes] != '\t' {
		return false
	}
	return strings.TrimSpace(line[hashes:]) != ""
}

func agentIsMarkdownTableSeparatorLine(line string) bool {
	if !strings.Contains(line, "|") {
		return false
	}
	inner := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(line), "|"), "|")
	cells := strings.Split(inner, "|")
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		s := strings.TrimSpace(cell)
		if s == "" {
			return false
		}
		dashes := 0
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '-':
				dashes++
			case ':':
			default:
				return false
			}
		}
		if dashes == 0 {
			return false
		}
	}
	return true
}

func agentIsMarkdownListLine(line string) bool {
	if len(line) >= 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && (line[1] == ' ' || line[1] == '\t') {
		return strings.TrimSpace(line[2:]) != ""
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits >= 1 && digits <= 9 && digits+1 < len(line) && (line[digits] == '.' || line[digits] == ')') && (line[digits+1] == ' ' || line[digits+1] == '\t') {
		return strings.TrimSpace(line[digits+2:]) != ""
	}
	return false
}

// codexIsRichCommentary classifies whether an intermediate commentary update is
// a standalone structured report (Markdown table, headed section, multi-item or
// multi-paragraph report, or long prose) that should remain visible inline even
// after newer short progress notes arrive in Minimal Streaming Mode.
func agentIsRichCommentary(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	charLen := utf8.RuneCountInString(trimmed)
	weightedLen := 0
	for _, r := range trimmed {
		if r >= 0x2E80 {
			weightedLen += 2
		} else {
			weightedLen++
		}
	}
	if charLen >= 900 || weightedLen >= 900 {
		return true
	}
	lines := strings.Split(trimmed, "\n")
	inFence := false
	hasFence := false
	hasHeading := false
	hasPipeRow := false
	hasTableSep := false
	listItems := 0
	paragraphs := 0
	inParagraph := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			hasFence = true
			if !inParagraph {
				paragraphs++
				inParagraph = true
			}
			continue
		}
		if inFence {
			continue
		}
		if line == "" {
			inParagraph = false
			continue
		}
		if !inParagraph {
			paragraphs++
			inParagraph = true
		}
		if agentIsMarkdownHeadingLine(line) {
			hasHeading = true
		}
		if strings.Count(line, "|") >= 2 {
			if agentIsMarkdownTableSeparatorLine(line) {
				hasTableSep = true
			} else {
				hasPipeRow = true
			}
		}
		if agentIsMarkdownListLine(line) {
			listItems++
		}
	}
	if hasPipeRow && hasTableSep {
		return true
	}
	if hasHeading && (charLen >= 300 || weightedLen >= 300) {
		return true
	}
	if charLen >= 450 || weightedLen >= 450 {
		if hasFence || listItems >= 3 || paragraphs >= 2 {
			return true
		}
	}
	return false
}

func agentMinimalTurnElapsedMs(c *ui.Context, gs *agentTimelineGroupState, sv *agentSessionView, sessTurnStartMs int64, traceKey string, seg agentTurnSegment, sum agentTurnTraceSummary, tick bool) int64 {
	if gs.activeItemID != traceKey || gs.started.IsZero() {
		start := c.Now()
		foundStart := false
		if seg.userItem != nil && seg.userItem.SentAtMs > 0 {
			start = time.UnixMilli(seg.userItem.SentAtMs)
			foundStart = true
		}
		if !foundStart && sv != nil && seg.turnID != "" && sv.turnStartedAtMs != nil {
			if ts := sv.turnStartedAtMs[seg.turnID]; ts > 0 {
				start = time.UnixMilli(ts)
				foundStart = true
			}
		}
		if !foundStart {
			for _, it := range seg.traceItems {
				if it == nil {
					continue
				}
				ts := it.StartedAtMs
				if ts <= 0 {
					ts = it.SentAtMs
				}
				if ts > 0 {
					start = time.UnixMilli(ts)
					foundStart = true
					break
				}
			}
		}
		if !foundStart && sessTurnStartMs > 0 {
			start = time.UnixMilli(sessTurnStartMs)
		}
		gs.activeItemID = traceKey
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	if sum.traceDurMs > elapsedMs {
		elapsedMs = sum.traceDurMs
	}
	if tick && !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}

func (a *app) renderAgentMinimalRunningTrace(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	pv *agentPaneView, blockID string, sv *agentSessionView,
	projectRoot, traceKey string, seg agentTurnSegment, sum agentTurnTraceSummary,
	groups []agentTimelineGroup,
) {
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)
	mdOpts := a.agentTraceMarkdownOptions(c, t, p, tones, pv, blockID, projectRoot, tx)

	lastTextIdx := -1
	for i, g := range groups {
		if g.kind == agentTimelineText && len(g.items) > 0 && strings.TrimSpace(g.items[0].Text) != "" {
			lastTextIdx = i
		}
	}
	var foldedTextGroups []agentTimelineGroup
	var inlineTextGroups []agentTimelineGroup
	var liveSubagentGroups []agentTimelineGroup
	var leadingSchedulerEvents []agentTimelineGroup
	var trailingSchedulerEvents []agentTimelineGroup
	var allWorkItems []*agentRenderItem
	seenNonScheduler := false
	for i, g := range groups {
		if g.kind == agentTimelineSchedulerEvent {
			if !seenNonScheduler {
				leadingSchedulerEvents = append(leadingSchedulerEvents, g)
			} else {
				trailingSchedulerEvents = append(trailingSchedulerEvents, g)
			}
			continue
		}
		if g.kind == agentTimelineSubagents {
			seenNonScheduler = true
			liveSubagentGroups = append(liveSubagentGroups, g)
			continue
		}
		if g.kind == agentTimelineText {
			if len(g.items) == 0 || strings.TrimSpace(g.items[0].Text) == "" {
				continue
			}
			seenNonScheduler = true
			if i == lastTextIdx || agentIsRichCommentary(g.items[0].Text) {
				inlineTextGroups = append(inlineTextGroups, g)
			} else {
				foldedTextGroups = append(foldedTextGroups, g)
			}
			continue
		}
		seenNonScheduler = true
		allWorkItems = append(allWorkItems, g.items...)
	}

	for _, sg := range leadingSchedulerEvents {
		a.renderAgentTimelineGroup(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, sg, false, false, 0)
	}

	clockGs := sv.timelineGroupState(traceKey + ":turn-clock")
	var activeTool *agentRenderItem
	for i := len(allWorkItems) - 1; i >= 0; i-- {
		it := allWorkItems[i]
		if it != nil && it.Kind != "thought" && (!it.Completed || it.Status == "running") && !agentItemBackgroundRunning(it) {
			activeTool = it
			break
		}
	}
	var liveThoughtItems []*agentRenderItem
	if activeTool == nil && len(groups) > 0 {
		lastG := groups[len(groups)-1]
		if lastG.running {
			switch lastG.kind {
			case agentTimelineThinking:
				liveThoughtItems = lastG.items
			case agentTimelineTools:
				lastSt := inspectAgentWorkGroup(lastG.items)
				if lastSt.activeTool == nil && lastSt.runningTailThought != nil {
					liveThoughtItems = []*agentRenderItem{lastSt.runningTailThought}
				}
			}
		}
	}
	var sessTurnStartMs int64
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.HasActiveWork() && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			sessTurnStartMs = *sess.TurnStartedAt
		}
	}
	tickClock := len(foldedTextGroups) > 0 || activeTool != nil || len(liveThoughtItems) > 0
	elapsedMs := agentMinimalTurnElapsedMs(c, clockGs, sv, sessTurnStartMs, traceKey, seg, sum, tickClock)
	if elapsedMs > 0 {
		if sv.traceLiveElapsedMs == nil {
			sv.traceLiveElapsedMs = make(map[string]int64)
		}
		if elapsedMs > sv.traceLiveElapsedMs[traceKey] {
			sv.traceLiveElapsedMs[traceKey] = elapsedMs
		}
		if seg.turnID != "" && seg.turnID != traceKey && elapsedMs > sv.traceLiveElapsedMs[seg.turnID] {
			sv.traceLiveElapsedMs[seg.turnID] = elapsedMs
		}
	}

	if len(foldedTextGroups) > 0 {
		updatesKey := traceKey + ":updates"
		updatesGs := sv.timelineGroupState(updatesKey)
		updatesExpanded := agentResolveGroupExpanded(updatesGs, false)
		updatesLabel := tx.AgentWorkedForUpdates(formatAgentWorkDuration(max(int64(1000), elapsedMs)), len(foldedTextGroups))
		ui.Column(c.Key("timeline-group-" + updatesKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
			var updatesProg float32
			ui.Row(c.Key("timeline-row-wrap-" + updatesKey)).FillWidth().MinWidth(0).Children(func() {
				row := ui.ButtonBase(c.Key("timeline-row-"+updatesKey)).MaxWidthPercent(100).MinHeight(workspaceControlSize(c, 26)).
					Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
					MinWidth(0).Shrink(1).Label(updatesLabel)
				trackAgentDisclosureAnchor(pv, "timeline-row:"+updatesKey, row)
				updatesProg = a.agentProgress(row, "timeline-expand-"+updatesKey, updatesExpanded, c)
				if pv != nil && ((updatesExpanded && updatesProg < 0.999) || (!updatesExpanded && updatesProg > 0.005)) {
					pv.disclosureAnimating = true
				}
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if touchHover(c, row) {
					row.Background(p.Hover)
				}
				applyTouchPressScale(c, row, 0.985, disableMotion)
				row.Children(func() {
					activeRow := touchHover(c, row) || row.Pressed()
					color := agentTraceLabelColor(t.Dark, p, activeRow)
					chevCol := agentTraceMetaColor(t.Dark, p, activeRow)
					renderAgentMorphLabel(c, "work-label-"+updatesKey, updatesLabel, traceFont, color,
						agentLabelStyle{DisableMotion: disableMotion}).Shrink(1)
					renderAgentTraceChevron(c, updatesProg*90, chevCol)
				})
				row.OnClick(func() {
					a.touchHapticSelection(c)
					armAgentDisclosureAnchor(pv, "timeline-row:"+updatesKey, row, disableMotion)
					next := !updatesExpanded
					if pv != nil && pv.scroll.MaxY > 2 {
						pv.pinnedBottom = false
					}
					if next {
						updatesGs.override = 1
						sv.disclosureExpandSeq++
					} else {
						updatesGs.override = -1
						if pv != nil && pv.holdScrollFrames < 2 {
							pv.holdScrollFrames = 2
						}
					}
				})
			})
			if updatesExpanded || updatesProg > 0.005 {
				a.renderAgentTimelineBody(c, t, p, tones, tx, pv, blockID, sv, projectRoot, updatesKey, updatesProg, updatesExpanded, 0, false, func() {
					for _, fg := range foldedTextGroups {
						a.renderAgentTimelineGroup(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, fg, false, false, 0)
					}
				})
			}
		})
	}

	for _, ig := range inlineTextGroups {
		a.renderAgentTimelineGroup(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, ig, false, false, 0)
	}
	for _, sg := range trailingSchedulerEvents {
		a.renderAgentTimelineGroup(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, sg, false, false, 0)
	}

	ephemeralKey := traceKey + ":ephemeral"
	ephGs := sv.timelineGroupState(ephemeralKey)
	anyChildExpanded := false
	for _, it := range allWorkItems {
		if it != nil && sv.isToolExpanded(it) {
			anyChildExpanded = true
			break
		}
	}
	hasWorkItems := len(allWorkItems) > 0
	ephExpanded := hasWorkItems && agentResolveGroupExpanded(ephGs, anyChildExpanded)
	workStats := inspectAgentWorkGroup(allWorkItems)

	ephLabel := tx.AgentWorkingLive()
	ephShimmer := true
	showLiveTimer := false
	showPostWorkWorking := false
	switch {
	case activeTool != nil:
		if current := agentToolStepLabel(tx, projectRoot, activeTool); strings.TrimSpace(current) != "" {
			ephLabel = current
		}
		showLiveTimer = true
	case len(liveThoughtItems) > 0:
		activeID := agentItemKey(liveThoughtItems[len(liveThoughtItems)-1])
		thinkRawMs := agentLiveThinkingRawElapsedMs(c, ephGs, activeID, liveThoughtItems)
		if thinkRawMs < 1000 {
			ephLabel = tx.AgentThinkingBare()
		} else {
			ephLabel = tx.AgentThinkingFor(formatAgentWorkDuration(thinkRawMs))
		}
	case workStats.toolCount > 0:
		// All tool steps finished while waiting for the model's answer:
		// switch the group header immediately to past tense instead of
		// leaving a stale "Running ..." header fighting completed children.
		// Show a trailing "Working" line only while expanded so collapsed
		// turns never bounce vertically between consecutive tool calls.
		ephLabel = agentToolGroupSummary(tx, projectRoot, allWorkItems)
		ephShimmer = !ephExpanded
		showPostWorkWorking = ephExpanded
	}

	stepsSuffix := ""
	if workStats.toolCount >= 2 {
		stepsSuffix = tx.AgentTraceSteps(workStats.toolCount)
	}
	accessLabel := ephLabel
	if stepsSuffix != "" {
		accessLabel = ephLabel + " " + stepsSuffix
	}
	var ephProg float32
	ui.Column(c.Key("timeline-group-" + ephemeralKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		ui.Row(c.Key("timeline-row-wrap-" + ephemeralKey)).FillWidth().MinWidth(0).Children(func() {
			ephRow := ui.ButtonBase(c.Key("timeline-row-"+ephemeralKey)).MaxWidthPercent(100).MinHeight(workspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(accessLabel)
			trackAgentDisclosureAnchor(pv, "timeline-row:"+ephemeralKey, ephRow)
			ephProg = a.agentProgress(ephRow, "timeline-expand-"+ephemeralKey, ephExpanded, c)
			if pv != nil && ((ephExpanded && ephProg < 0.999) || (!ephExpanded && ephProg > 0.005)) {
				pv.disclosureAnimating = true
			}
			if hasWorkItems {
				if ephRow.Pressed() {
					ephRow.Background(p.Pressed)
				} else if ephRow.Hovered() {
					ephRow.Background(p.Hover)
				}
			}
			ephRow.Children(func() {
				activeRow := hasWorkItems && (ephRow.Hovered() || ephRow.Pressed())
				color := agentTraceLabelColor(t.Dark, p, activeRow)
				metaCol := agentTraceMetaColor(t.Dark, p, activeRow)
				if ephShimmer {
					renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
				}
				renderAgentMorphLabel(c, "work-label-"+ephemeralKey, ephLabel, traceFont, color,
					agentShimmerStyle(t.Dark, p, color, ephShimmer, disableMotion)).Shrink(1)
				if showLiveTimer && elapsedMs >= 1000 {
					ui.Text(c, formatAgentWorkDuration(elapsedMs)).FontSize(traceFont).
						TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0).Padding(0, 0, 0, 3)
				}
				if !ephExpanded && workStats.hasFailed {
					failBadge := tx.AgentToolFailed()
					if workStats.failedCount == 1 && workStats.failedExitCode != nil {
						failBadge = tx.AgentToolExitCode(strconv.Itoa(int(*workStats.failedExitCode)))
					}
					ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
						ui.Text(c, failBadge).FontSize(10).TextColor(p.DangerOnContainer).FontFeatures("tnum").SingleLine()
					})
				}
				if hasWorkItems {
					renderAgentTraceChevron(c, ephProg*90, metaCol)
				}
			})
			if hasWorkItems {
				ephRow.OnClick(func() {
					armAgentDisclosureAnchor(pv, "timeline-row:"+ephemeralKey, ephRow, disableMotion)
					next := !ephExpanded
					if pv != nil && pv.scroll.MaxY > 2 {
						pv.pinnedBottom = false
					}
					if next {
						ephGs.override = 1
						sv.disclosureExpandSeq++
					} else {
						ephGs.override = -1
						if pv != nil && pv.holdScrollFrames < 2 {
							pv.holdScrollFrames = 2
						}
					}
				})
			}
		})
		if hasWorkItems && (ephExpanded || ephProg > 0.005) {
			a.renderAgentTimelineBody(c, t, p, tones, tx, pv, blockID, sv, projectRoot, ephemeralKey, ephProg, ephExpanded, 0, false, func() {
				a.renderAgentWorkItemsChronological(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, traceKey, allWorkItems, false, 0)
			})
		}
		if showPostWorkWorking {
			workCol := agentTraceLabelColor(t.Dark, p, false)
			ui.Row(c.Key("trace-post-work-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
				MinHeight(workspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
				renderAgentMorphLabel(c, "trace-post-work-label-"+traceKey, tx.AgentWorkingLive(), traceFont, workCol,
					agentShimmerStyle(t.Dark, p, workCol, true, disableMotion)).Shrink(1)
			})
		}
	})
	if !ephExpanded && ephProg <= 0.005 {
		if bg := agentBackgroundRunningItems(seg.traceItems); len(bg) > 0 {
			for _, it := range bg {
				a.renderAgentTraceToolStep(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, it, 0, true)
			}
		}
	}
	for _, sg := range liveSubagentGroups {
		a.renderAgentSubagentGroup(c, t, p, tones, tx, pv, blockID, sv, traceKey, sg, false)
	}
}

func (a *app) renderAgentTimelineGroups(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, pv *agentPaneView, blockID string, sv *agentSessionView, projectRoot, traceKey string, groups []agentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	for i, g := range groups {
		gp := float32(0)
		if i == 0 {
			gp = glintProg
		}
		a.renderAgentTimelineGroup(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, g, forceOpen, flattenTools, gp)
	}
}

type agentWorkGroupStats struct {
	toolCount          int
	hasFailed          bool
	failedExitCode     *int32
	failedCount        int
	activeTool         *agentRenderItem
	lastTool           *agentRenderItem
	runningTailThought *agentRenderItem
}

func inspectAgentWorkGroup(items []*agentRenderItem) agentWorkGroupStats {
	var st agentWorkGroupStats
	for _, it := range items {
		if it == nil || it.Kind == "thought" {
			continue
		}
		st.toolCount++
		st.lastTool = it
		if !it.Completed || it.Status == "running" {
			st.activeTool = it
		}
		if it.Status == "failed" || (it.ExitCode != nil && *it.ExitCode != 0) {
			st.hasFailed = true
			st.failedCount++
			if it.ExitCode != nil && *it.ExitCode != 0 {
				st.failedExitCode = it.ExitCode
			}
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it == nil {
			continue
		}
		if it.Kind == "thought" && (!it.Completed || it.Status == "running") {
			st.runningTailThought = it
		}
		break
	}
	return st
}

func agentLiveThinkingRawElapsedMs(c *ui.Context, gs *agentTimelineGroupState, activeID string, items []*agentRenderItem) int64 {
	if gs.activeItemID != activeID || gs.started.IsZero() {
		start := c.Now()
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] == nil {
				continue
			}
			ts := items[i].StartedAtMs
			if ts <= 0 {
				ts = items[i].SentAtMs
			}
			if ts > 0 {
				start = time.UnixMilli(ts)
				break
			}
		}
		gs.activeItemID = activeID
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	if !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}

func agentLiveThinkingElapsedMs(c *ui.Context, gs *agentTimelineGroupState, activeID string, items []*agentRenderItem) int64 {
	return max(int64(1000), agentLiveThinkingRawElapsedMs(c, gs, activeID, items))
}

func agentLiveGroupElapsedMs(c *ui.Context, gs *agentTimelineGroupState, groupID string, items []*agentRenderItem) int64 {
	if gs.activeItemID != groupID || gs.started.IsZero() {
		start := c.Now()
		var sumMs int64
		for _, it := range items {
			if it == nil {
				continue
			}
			if it.DurationMs > 0 {
				sumMs += it.DurationMs
			}
			ts := it.StartedAtMs
			if ts <= 0 {
				ts = it.SentAtMs
			}
			if ts > 0 {
				t := time.UnixMilli(ts)
				if t.Before(start) {
					start = t
				}
			}
		}
		if sumMs > 0 && c.Now().Sub(start).Milliseconds() < sumMs {
			start = c.Now().Add(-time.Duration(sumMs) * time.Millisecond)
		}
		gs.activeItemID = groupID
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	var sumMs int64
	for _, it := range items {
		if it != nil && it.DurationMs > 0 {
			sumMs += it.DurationMs
		}
	}
	if sumMs > elapsedMs {
		elapsedMs = sumMs
	}
	if !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}

func agentAnyItemDetailTruncated(items []*agentRenderItem) *agentRenderItem {
	for _, it := range items {
		if it != nil && it.DetailTruncated {
			return it
		}
	}
	return nil
}

func (a *app) renderAgentThoughtDisclosure(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	mdOpts *markdown.Options, pv *agentPaneView, blockID string, sv *agentSessionView,
	projectRoot, stateKey string, items []*agentRenderItem, running bool, durationMs int64,
	forceOpen bool, glintProg float32,
) {
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)
	body := agentThoughtGroupBody(items)
	truncItem := agentAnyItemDetailTruncated(items)
	hasBody := body != "" || truncItem != nil
	gs := sv.timelineGroupState(stateKey)
	expanded := agentResolveGroupExpanded(gs, forceOpen) && hasBody
	sessID := ""
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	if expanded && truncItem != nil && sessID != "" {
		for _, it := range items {
			if it != nil && it.DetailTruncated && !it.DetailLoading && !it.DetailError {
				a.agentPullItemDetailDeferred(sessID, it.TurnID, it.ID)
			}
		}
	}
	label := tx.AgentThoughtDone()
	if running {
		activeID := ""
		if len(items) > 0 && items[len(items)-1] != nil {
			activeID = agentItemKey(items[len(items)-1])
		}
		rawMs := agentLiveThinkingRawElapsedMs(c, gs, activeID, items)
		if rawMs < 1000 {
			label = tx.AgentThinkingBare()
		} else {
			label = tx.AgentThinkingFor(formatAgentWorkDuration(rawMs))
		}
	} else if durationMs > 0 {
		label = tx.AgentThoughtFor(formatAgentWorkDuration(durationMs))
	}
	ui.Column(c.Key("timeline-group-" + stateKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var rowProg float32
		ui.Row(c.Key("timeline-row-wrap-" + stateKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+stateKey)).MaxWidthPercent(100).MinHeight(workspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(label)
			trackAgentDisclosureAnchor(pv, "thought:"+stateKey, row)
			rowProg = a.agentProgress(row, "timeline-expand-"+stateKey, expanded, c)
			if pv != nil && ((expanded && rowProg < 0.999) || (!expanded && rowProg > 0.005)) {
				pv.disclosureAnimating = true
			}
			if hasBody {
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if touchHover(c, row) {
					row.Background(p.Hover)
				}
				applyTouchPressScale(c, row, 0.985, disableMotion)
			}
			row.Children(func() {
				activeRow := hasBody && (touchHover(c, row) || row.Pressed())
				color := agentTraceLabelColor(t.Dark, p, activeRow)
				chevCol := agentTraceMetaColor(t.Dark, p, activeRow)
				if running {
					renderAgentTimelineLoader(c, sessID, traceFont, t.Dark, p, disableMotion)
				}
				renderAgentMorphLabel(c, "work-label-"+stateKey, label, traceFont, color,
					agentShimmerStyle(t.Dark, p, color, running, disableMotion)).Shrink(1)
				if hasBody {
					renderAgentTraceChevron(c, rowProg*90, chevCol)
				}
			})
			if hasBody {
				row.OnClick(func() {
					a.touchHapticSelection(c)
					next := !expanded
					armAgentDisclosureAnchor(pv, "thought:"+stateKey, row, disableMotion)
					if next {
						gs.override = 1
						sv.disclosureExpandSeq++
						if truncItem != nil && sessID != "" {
							for _, it := range items {
								if it != nil && it.DetailTruncated {
									it.DetailError = false
									a.agentPullItemDetail(sessID, it.TurnID, it.ID)
								}
							}
						}
					} else {
						gs.override = -1
						if pv != nil && pv.holdScrollFrames < 2 {
							pv.holdScrollFrames = 2
						}
					}
				})
			}
		})
		if hasBody && (expanded || rowProg > 0.005) {
			a.renderAgentTimelineBody(c, t, p, tones, tx, pv, blockID, sv, projectRoot, stateKey, rowProg, expanded, 200, running, func() {
				if body != "" {
					if running {
						reveal := mdOpts.Reveal
						mdOpts.Reveal = agentStreamReveal
						if disableMotion {
							mdOpts.Reveal = agentInstantReveal
						}
						thMd := workbench.RenderMarkdown(c, body, mdOpts, true)
						if pv != nil && !markdown.Revealed(thMd) {
							pv.streamingActive = true
						}
						mdOpts.Reveal = reveal
					} else {
						workbench.RenderMarkdown(c, body, mdOpts, false)
					}
				}
				if truncItem != nil {
					a.renderAgentItemPullStatus(c, t, p, tones, tx, sessID, sv, truncItem, "thought-pull-"+stateKey)
				}
			})
		}
	})
}

func (a *app) renderAgentWorkItemsChronological(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	mdOpts *markdown.Options, pv *agentPaneView, blockID string, sv *agentSessionView,
	projectRoot, traceKey string, items []*agentRenderItem, forceOpen bool, firstGlintProg float32,
) {
	renderedFirst := false
	for i := 0; i < len(items); {
		it := items[i]
		if it == nil {
			i++
			continue
		}
		gp := float32(0)
		if !renderedFirst {
			gp = firstGlintProg
			renderedFirst = true
		}
		if it.Kind == "thought" {
			j := i + 1
			var sub []*agentRenderItem
			subRunning := false
			var subDur int64
			for k := i; k < len(items) && items[k] != nil && items[k].Kind == "thought"; k++ {
				j = k + 1
				sub = append(sub, items[k])
				if !items[k].Completed || items[k].Status == "running" {
					subRunning = true
				}
				if items[k].DurationMs > 0 {
					subDur += items[k].DurationMs
				}
			}
			if subRunning {
				for m := j; m < len(items); m++ {
					if items[m] != nil && items[m].Completed && items[m].Status != "running" {
						subRunning = false
						break
					}
				}
			}
			a.renderAgentThoughtDisclosure(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, traceKey+":subthink:"+agentItemKey(it), sub, subRunning, subDur, forceOpen, gp)
			i = j
			continue
		}
		a.renderAgentTraceToolStep(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, it, gp, false)
		i++
	}
}

func (a *app) renderAgentTimelineGroup(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, pv *agentPaneView, blockID string, sv *agentSessionView, projectRoot, traceKey string, g agentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	mdOpts := a.agentTraceMarkdownOptions(c, t, p, tones, pv, blockID, projectRoot, tx)
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)

	switch g.kind {
	case agentTimelineText:
		var first *agentRenderItem
		body := ""
		if len(g.items) > 0 && g.items[0] != nil {
			first = g.items[0]
			body = strings.TrimSpace(a.assistantDisplayTextForRender(first))
		}
		if body == "" && (first == nil || !first.DetailTruncated) {
			return
		}
		sessID := ""
		engine := ""
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
			engine = a.effectivePaneEngine(blk, pv)
		}
		commCol := ui.Column(c.Key("timeline-text-"+g.key)).FillWidth().MinWidth(0).Padding(3, 6, 3, 2).Gap(4)
		commHovered := commCol.Hovered() || usesTouchControls(c)
		commCol.Children(func() {
			if body != "" {
				workbench.RenderMarkdown(c, body, mdOpts, false)
			}
			if first != nil && first.DetailTruncated {
				a.renderAgentItemPullStatus(c, t, p, tones, tx, sessID, sv, first, "commentary-pull-"+g.key)
			}
			if first != nil {
				a.renderAssistantTranslationOverlay(c, t, p, tones, tx, pv, blockID, sv, first, mdOpts)
				if commHovered {
					a.renderHoverTranslateActionButton(c, tones, p, tx, sessID, engine, sv, first, disableMotion)
				}
			}
		})
		return
	case agentTimelineThinking:
		a.renderAgentThoughtDisclosure(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, traceKey+":think:"+g.key, g.items, g.running, g.durationMs, forceOpen, glintProg)
		return
	case agentTimelineSubagents:
		a.renderAgentSubagentGroup(c, t, p, tones, tx, pv, blockID, sv, traceKey, g, forceOpen)
		return
	case agentTimelineSchedulerEvent:
		if len(g.items) > 0 && g.items[0] != nil {
			switch g.items[0].Kind {
			case agentsvc.TurnItemKindExtensionArtifact:
				a.renderAgentExtensionArtifactCard(c, t, p, tones, tx, blockID, g.items[0], g.items[0] == sv.latestRyugiReview, ryugiReviewStatus(g.items[0].ArtifactCard, tx))
			case agentsvc.TurnItemKindExtensionEvent:
				a.renderAgentExtensionEventCard(c, t, p, tones, tx, blockID, g.items[0])
			default:
				a.renderAgentSchedulerEventCard(c, t, p, tones, tx, sv, blockID, g.items[0])
			}
		}
		return
	case agentTimelineTools:
		if len(g.items) == 1 {
			a.renderAgentTraceToolStep(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, g.items[0], glintProg, true)
			return
		}
		st := inspectAgentWorkGroup(g.items)
		if (flattenTools || st.toolCount == 1) && !g.running {
			a.renderAgentWorkItemsChronological(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, traceKey, g.items, forceOpen, glintProg)
			return
		}
		anyChildExpanded := false
		for _, it := range g.items {
			if it != nil && sv.isToolExpanded(it) {
				anyChildExpanded = true
				break
			}
		}
		stateKey := traceKey + ":think:" + g.key
		gs := sv.timelineGroupState(stateKey)
		expanded := agentResolveGroupExpanded(gs, forceOpen || anyChildExpanded)
		label := agentToolGroupSummary(tx, projectRoot, g.items)
		groupShimmer := false
		var groupLiveMs int64
		if g.running {
			switch {
			case st.activeTool != nil:
				if current := agentToolStepLabel(tx, projectRoot, st.activeTool); strings.TrimSpace(current) != "" {
					label = current
				}
				groupShimmer = true
				groupLiveMs = agentLiveGroupElapsedMs(c, gs, stateKey, g.items)
				if groupLiveMs > 0 {
					if sv.traceLiveElapsedMs == nil {
						sv.traceLiveElapsedMs = make(map[string]int64)
					}
					if groupLiveMs > sv.traceLiveElapsedMs[traceKey] {
						sv.traceLiveElapsedMs[traceKey] = groupLiveMs
					}
				}
			case st.runningTailThought != nil:
				rawMs := agentLiveThinkingRawElapsedMs(c, gs, agentItemKey(st.runningTailThought), []*agentRenderItem{st.runningTailThought})
				if rawMs < 1000 {
					label = tx.AgentThinkingBare()
				} else {
					label = tx.AgentThinkingFor(formatAgentWorkDuration(rawMs))
				}
				groupShimmer = true
			}
		}
		stepsSuffix := ""
		if st.toolCount >= 2 {
			stepsSuffix = tx.AgentTraceSteps(st.toolCount)
		}
		accessLabel := label
		if stepsSuffix != "" {
			accessLabel = label + " " + stepsSuffix
		}
		ui.Column(c.Key("timeline-group-" + stateKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
			var rowProg float32
			ui.Row(c.Key("timeline-row-wrap-" + stateKey)).FillWidth().MinWidth(0).Children(func() {
				row := ui.ButtonBase(c.Key("timeline-row-"+stateKey)).MaxWidthPercent(100).MinHeight(workspaceControlSize(c, 26)).
					Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
					MinWidth(0).Shrink(1).Label(accessLabel)
				trackAgentDisclosureAnchor(pv, "group:"+stateKey, row)
				rowProg = a.agentProgress(row, "timeline-expand-"+stateKey, expanded, c)
				if pv != nil && ((expanded && rowProg < 0.999) || (!expanded && rowProg > 0.005)) {
					pv.disclosureAnimating = true
				}
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if touchHover(c, row) {
					row.Background(p.Hover)
				}
				applyTouchPressScale(c, row, 0.985, disableMotion)
				row.Children(func() {
					if !expanded && st.hasFailed {
						agentTraceStatusGutter(c).Children(func() {
							ui.Box(c).Size(4.5, 4.5).Radius(2.25).Background(p.Danger)
						})
					}
					activeRow := touchHover(c, row) || row.Pressed()
					color := agentTraceLabelColor(t.Dark, p, activeRow)
					metaCol := agentTraceMetaColor(t.Dark, p, activeRow)
					if groupShimmer && !expanded {
						renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
					}
					renderAgentMorphLabel(c, "work-label-"+stateKey, label, traceFont, color,
						agentShimmerStyle(t.Dark, p, color, groupShimmer, disableMotion)).Shrink(1)
					if groupLiveMs >= 1000 {
						ui.Text(c, formatAgentWorkDuration(groupLiveMs)).FontSize(traceFont).
							TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0).Padding(0, 0, 0, 3)
					}
					if !expanded && st.hasFailed {
						failBadge := tx.AgentToolFailed()
						if st.failedCount == 1 && st.failedExitCode != nil {
							failBadge = tx.AgentToolExitCode(strconv.Itoa(int(*st.failedExitCode)))
						}
						ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
							ui.Text(c, failBadge).FontSize(10).TextColor(p.DangerOnContainer).FontFeatures("tnum").SingleLine()
						})
					}
					renderAgentTraceChevron(c, rowProg*90, metaCol)
				})
				row.OnClick(func() {
					a.touchHapticSelection(c)
					next := !expanded
					armAgentDisclosureAnchor(pv, "group:"+stateKey, row, disableMotion)
					if pv != nil && pv.scroll.MaxY > 2 {
						pv.pinnedBottom = false
					}
					if next {
						gs.override = 1
						sv.disclosureExpandSeq++
					} else {
						gs.override = -1
						if pv != nil && pv.holdScrollFrames < 2 {
							pv.holdScrollFrames = 2
						}
					}
				})
			})
			if expanded || rowProg > 0.005 {
				a.renderAgentTimelineBody(c, t, p, tones, tx, pv, blockID, sv, projectRoot, stateKey, rowProg, expanded, 0, false, func() {
					a.renderAgentWorkItemsChronological(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, traceKey, g.items, forceOpen, 0)
				})
			}
		})
		return
	}
}

func (a *app) renderAgentTimelineBody(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, pv *agentPaneView, blockID string, sv *agentSessionView, projectRoot, stateKey string, prog float32, expanded bool, maxHeight float32, follow bool, body func()) {
	clip := ui.Column(c.Key("timeline-clip-" + stateKey)).FillWidth().MinWidth(0).Shrink(0)
	var inner ui.Element
	clip.Children(func() {
		inner = ui.Column(c.Key("timeline-body-"+stateKey)).FillWidth().MinWidth(0).Shrink(0).
			Padding(3, 0, 4, 16).Gap(1)
		inner.Translate(0, (1-prog)*-4)
		inner.Opacity(max(0, min(1, prog)))
		inner.Children(func() {
			if maxHeight <= 0 {
				ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(body)
				return
			}
			gs := sv.timelineGroupState(stateKey)
			if gs.scroll == nil {
				gs.scroll = &ui.ScrollState{}
			}
			if !gs.followPrimed {
				gs.followPrimed = true
				gs.pinnedBottom = follow
			}
			if follow {
				if !gs.scroll.Scrolling() && gs.scroll.MaxY > 0 {
					distFromBottom := gs.scroll.MaxY - gs.scroll.Y
					if gs.pinnedBottom && distFromBottom > 1 {
						gs.pinnedBottom = false
					} else if !gs.pinnedBottom && distFromBottom <= 1 {
						gs.pinnedBottom = true
					}
				}
				if gs.pinnedBottom && !gs.scroll.Scrolling() {
					gs.scroll.Y = gs.scroll.MaxY
				}
			}
			sc := ui.Scroll(c.Key("timeline-scroll-"+stateKey)).FillWidth().MinWidth(0).
				MaxHeight(maxHeight).TrackScroll(gs.scroll).
				ScrollbarAxes(false, true).ScrollbarStyle(agentReqScrollbarStyle(tones))
			sc.Draw(func(_ *ui.Painter, _ ui.Rect) {
				if follow && gs.pinnedBottom && !gs.scroll.Scrolling() && gs.scroll.MaxY > gs.scroll.Y+0.5 {
					gs.scroll.Y = gs.scroll.MaxY
					c.Invalidate()
				}
			})
			sc.Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(3).Children(body)
			})
		})
	})
	if prog < 0.999 {
		clip.ClipY().Height(max(0, prog) * inner.LayoutBounds().H).IgnoreInput(!expanded)
	}
}

func agentToolStepHasDetail(item *agentRenderItem) bool {
	if item == nil {
		return false
	}
	if item.HasDetail || item.DetailTruncated {
		return true
	}
	if strings.TrimSpace(item.ApprovalOutcome) != "" {
		return true
	}
	switch item.Kind {
	case "command":
		if strings.TrimSpace(item.Output) != "" {
			return true
		}
		return strings.TrimSpace(agentsvc.UnwrapShellCommand(item.Command)) != ""
	case "file_change":
		if len(item.Changes) > 1 {
			return true
		}
		for _, ch := range item.Changes {
			if strings.TrimSpace(ch.Diff) != "" {
				return true
			}
		}
		return false
	case "mcp_tool":
		return strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Output) != "" || strings.TrimSpace(item.Text) != "" || len(item.Media) > 0
	case "plan":
		return strings.TrimSpace(item.Text) != ""
	case "collab":
		return strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != "" || len(item.Subagents) > 0
	case "web_search":
		return strings.TrimSpace(item.Output) != "" || agentCommandClamped(item.Query)
	case "image_view":
		return strings.TrimSpace(item.Query) != ""
	default:
		if has, matched := agentBatch1StepHasDetail(item); matched {
			return has
		}
		return false
	}
}

func agentStepPreviewTarget(projectRoot string, item *agentRenderItem) (filePreviewTarget, bool) {
	switch item.Kind {
	case "file_change":
		for _, ch := range item.Changes {
			if tgt, ok := makeFileChangePreviewTarget(ch, projectRoot); ok {
				return tgt, true
			}
		}
	case "image_view":
		if raw := strings.TrimSpace(item.Query); raw != "" {
			return parseFilePreviewTarget(raw, projectRoot)
		}
	case "command":
		for _, act := range item.Actions {
			if act.Kind == "read" && strings.TrimSpace(act.Path) != "" {
				if tgt, ok := parseFilePreviewTarget(act.Path, projectRoot); ok {
					return tgt, true
				}
			}
		}
	default:
		if tgt, ok, matched := agentBatch1StepPreviewTarget(projectRoot, item); matched {
			return tgt, ok
		}
	}
	return filePreviewTarget{}, false
}

func agentJoinedStepDiff(item *agentRenderItem) string {
	var parts []string
	for _, ch := range item.Changes {
		rows, _, _, _ := parseFileChangeDiffRows(ch)
		if len(rows) > 0 {
			lines := make([]string, 0, len(rows))
			for _, r := range rows {
				lines = append(lines, r.raw)
			}
			parts = append(parts, strings.Join(lines, "\n"))
		} else if d := strings.TrimSpace(ch.Diff); d != "" {
			parts = append(parts, d)
		}
	}
	return strings.Join(parts, "\n")
}

func (a *app) attachAgentStepContextMenu(el ui.Element, c *ui.Context, tx locales.Messages, blockID, projectRoot string, item *agentRenderItem) {
	if a.useTouchUI(c) {
		// Preserve native long-press text selection on touch screens instead of
		// intercepting long press with a context menu.
		return
	}
	services := c.Services()
	tgt, hasTarget := agentStepPreviewTarget(projectRoot, item)
	joinedDiff := agentJoinedStepDiff(item)
	cmdText := strings.TrimSpace(agentsvc.UnwrapShellCommand(item.Command))
	outText := strings.TrimSpace(item.Output)
	hasCommandCopy := item.Kind == "command" && (cmdText != "" || outText != "")
	hasFileActions := hasTarget || (item.Kind == "file_change" && joinedDiff != "")
	if !hasFileActions && !hasCommandCopy {
		return
	}

	canReveal := a.canOpenInLocalHostShell(a.blockWorkspaceServerIDByID(blockID))
	el.ContextMenu(func(menu *ui.Menu) {
		if hasTarget {
			if menu.Item(tx.FilePreviewOpenSplit()).Chosen() {
				a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
				services.Invalidate()
			}
			if canReveal && menu.Item(tx.FilePreviewRevealInFinder()).Chosen() {
				if a.runtimeReady {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(tgt.Path)
				}
			}
			if menu.Item(tx.AgentCopyPath()).Chosen() {
				services.WriteClipboard(tgt.Path)
			}
		}
		if item.Kind == "file_change" && joinedDiff != "" {
			if menu.Item(tx.AgentCopyDiff()).Chosen() {
				services.WriteClipboard(joinedDiff)
			}
		}
		if item.Kind == "command" {
			if cmdText != "" && menu.Item(tx.AgentCopyCommand()).Chosen() {
				services.WriteClipboard(cmdText)
			}
			if outText != "" && menu.Item(tx.AgentCopyOutput()).Chosen() {
				services.WriteClipboard(outText)
			}
		}
	})
}

func (a *app) renderAgentTraceToolStep(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, traceMdOpts *markdown.Options, pv *agentPaneView, blockID string, sv *agentSessionView, projectRoot string, item *agentRenderItem, glintProg float32, showStepTimer bool) {
	if item != nil && item.Kind == "subagent" {
		a.renderAgentSubagentRow(c, t, p, tones, tx, blockID, item, false)
		return
	}
	label, monoTarget := agentToolStepLabelParts(tx, projectRoot, item)
	hasDetail := agentToolStepHasDetail(item)
	running := !item.Completed || item.Status == "running"
	background := running && item.Kind == "command" && item.Background
	disableMotion := a.agentMotionDisabled(c)
	declined := item.Status == "declined" || item.Status == "interrupted"
	failed := item.Status != "interrupted" && (item.Status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0))

	totalAdd, totalDel := 0, 0
	for _, ch := range item.Changes {
		add, del := effectiveFileChangeCounts(ch)
		totalAdd += add
		totalDel += del
	}

	itemKey := agentItemKey(item)
	stepExpanded := sv.isToolExpanded(item)
	stepCol := ui.Column(c.Key("trace-step-" + itemKey)).Gap(0).MinWidth(0)
	var image *agentImageView
	if item.Kind == "image_view" && hasDetail {
		_, overridden := sv.expandedTools[itemKey]
		if !overridden {
			_, overridden = sv.expandedTools[item.ID]
		}
		image = a.loadAgentImageView(stepCol, blockID, projectRoot, item, !c.WindowHidden() && (!overridden || stepExpanded))
		if !overridden && image.hasThumbnail() {
			stepExpanded = true
		}
	}
	stepProg := a.agentProgress(stepCol, "tool-open", stepExpanded && hasDetail, c)
	if pv != nil && ((stepExpanded && hasDetail && stepProg < 0.999) || (!stepExpanded && stepProg > 0.005)) {
		pv.disclosureAnimating = true
	}
	a.attachAgentStepContextMenu(stepCol, c, tx, blockID, projectRoot, item)

	stepCol.Children(func() {
		stepFont := a.scaledDocFont(13.5)
		var stepLiveMs int64
		if showStepTimer && running {
			stepGs := sv.timelineGroupState("step-clock:" + itemKey)
			stepLiveMs = agentLiveGroupElapsedMs(c, stepGs, itemKey, []*agentRenderItem{item})
		}
		ui.Row(c.Key("trace-step-hdr-" + itemKey)).FillWidth().MinWidth(0).AlignItems(ui.Center).Children(func() {
			btn := ui.ButtonBase(c.Key("trace-step-toggle-"+itemKey)).MaxWidthPercent(100).MinHeight(workspaceControlSize(c, 26)).Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).
				Gap(4).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).Label(label)
			if hasDetail {
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if touchHover(c, btn) {
					btn.Background(p.Hover)
				}
				applyTouchPressScale(c, btn, 0.985, disableMotion)
			}
			btn.Children(func() {
				if background {
					agentTraceStatusGutter(c).Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent)
					})
				} else if !running && (failed || declined) {
					dotColor := tones.Tertiary
					if failed {
						dotColor = p.Danger
					} else {
						dotColor = p.Warning
					}
					agentTraceStatusGutter(c).Children(func() {
						ui.Box(c).Size(4.5, 4.5).Radius(2.25).Background(dotColor)
					})
				}

				activeRow := (touchHover(c, btn) || btn.Pressed()) && hasDetail
				labelColor := agentTraceLabelColor(t.Dark, p, activeRow)
				metaColor := agentTraceMetaColor(t.Dark, p, activeRow)
				_ = monoTarget
				if running && !background {
					renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), stepFont, t.Dark, p, disableMotion)
				}
				renderAgentMorphLabel(c, "step-label-"+itemKey, label, stepFont, labelColor,
					agentShimmerStyle(t.Dark, p, labelColor, running, disableMotion)).MinWidth(0).Shrink(1)

				if stepLiveMs >= 1000 {
					ui.Text(c, formatAgentWorkDuration(stepLiveMs)).FontSize(stepFont).
						TextColor(metaColor).FontFeatures("tnum").SingleLine().Shrink(0).Padding(0, 0, 0, 3)
				}
				if totalAdd > 0 {
					ui.Text(c, "+"+strconv.Itoa(totalAdd)).FontSize(11.5).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if totalDel > 0 {
					ui.Text(c, "-"+strconv.Itoa(totalDel)).FontSize(11.5).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				a.renderStepInlineMetaSummary(c, t, p, tones, tx, projectRoot, item)
				if item.Status == "interrupted" {
					ui.Box(c).Padding(1, 5).Radius(4).Background(p.WarningContainer).Shrink(0).Children(func() {
						ui.Text(c, tx.AgentToolInterrupted()).FontSize(10).TextColor(p.WarningOnContainer).SingleLine()
					})
				} else if item.ExitCode != nil && *item.ExitCode != 0 {
					ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
						ui.Text(c, tx.AgentToolExitCode(strconv.Itoa(int(*item.ExitCode)))).FontSize(10).TextColor(p.DangerOnContainer).FontFeatures("tnum").SingleLine()
					})
				} else if item.Status == "failed" {
					ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
						ui.Text(c, tx.AgentToolFailed()).FontSize(10).TextColor(p.DangerOnContainer).SingleLine()
					})
				} else if item.Status == "declined" {
					ui.Box(c).Padding(1, 5).Radius(4).Background(p.WarningContainer).Shrink(0).Children(func() {
						ui.Text(c, tx.AgentToolDeclined()).FontSize(10).TextColor(p.WarningOnContainer).SingleLine()
					})
				}
				if hasDetail {
					chevColor := metaColor
					if failed {
						chevColor = p.Danger
					} else if declined {
						chevColor = p.Warning
					}
					renderAgentTraceChevron(c, stepProg*90, chevColor)
				}
			})
			if background && item.ID != "" && a.agentCanStopBackgroundTask(blockID) {
				a.renderAgentStopTaskButton(
					c, p, tones, tx,
					"trace-step-stop-"+itemKey,
					blockID+":cmd:"+item.ID,
					tx.AgentStopCommandHint(),
					7, 4, disableMotion,
					func() {
						a.stopClaudeTaskForSession(blockID, item.ID)
					},
				)
			}
			if hasDetail {
				trackAgentDisclosureAnchor(pv, "step:"+itemKey, btn)
				btn.OnClick(func() {
					a.touchHapticSelection(c)
					next := !stepExpanded
					armAgentDisclosureAnchor(pv, "step:"+itemKey, btn, disableMotion)
					sv.setToolExpanded(item, next)
					sv.closeToolNavsForItem(itemKey)
					if item.ID != "" && item.ID != itemKey {
						sv.closeToolNavsForItem(item.ID)
					}
					if next {
						sv.setToolFullExpanded(item, false)
						delete(sv.toolScrolls, itemKey)
						if item.ID != "" {
							delete(sv.toolScrolls, item.ID)
						}
						sv.disclosureExpandSeq++
						if item.DetailTruncated {
							if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
								item.DetailError = false
								a.agentPullItemDetail(blk.SessionID, item.TurnID, item.ID)
							}
						}
					} else if pv != nil && pv.holdScrollFrames < 2 {
						pv.holdScrollFrames = 2
					}
				})
			}
		})

		if stepExpanded && item.DetailTruncated && !item.DetailLoading && !item.DetailError {
			if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
				a.agentPullItemDetailDeferred(blk.SessionID, item.TurnID, item.ID)
			}
		}

		if hasDetail && (stepExpanded || stepProg > 0.005) {
			clip := ui.Column(c.Key("tool-clip-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
			var inner ui.Element
			clip.Children(func() {
				inner = ui.Column(c.Key("tool-inner-"+itemKey)).Padding(4, 0, 6, 0).FillWidth().MinWidth(0).Shrink(0)
				inner.Children(func() {
					a.renderAgentToolCard(c, t, p, tones, tx, traceMdOpts, pv, blockID, sv, projectRoot, item, image)
				})
			})
			if stepProg < 0.999 {
				clip.ClipY().Height(max(0, stepProg) * inner.LayoutBounds().H).Opacity(max(0, min(1, stepProg))).IgnoreInput(!stepExpanded)
			}
		}
	})
}

const agentStopTaskConfirmTimeout = 4 * time.Second

// agentCanStopBackgroundTask reports whether the pane's session engine supports
// stopping an individual background task (currently Claude Code via stop_task).
func (a *app) agentCanStopBackgroundTask(blockID string) bool {
	if a == nil {
		return false
	}
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || strings.TrimSpace(blk.SessionID) == "" {
		return false
	}
	sess, ok := a.agentFindSession(blk.SessionID)
	return ok && sess.EffectiveEngine() == agentsvc.EngineClaude
}

// agentStopTaskConfirming tracks the inline two-step stop confirmation window
// and automatically resets it once the timeout expires.
func (a *app) agentStopTaskConfirming(c *ui.Context, confirmKey string) bool {
	if a == nil || confirmKey == "" || a.agent.stopTaskConfirmKey != confirmKey {
		return false
	}
	if a.agent.stopTaskConfirmAt.IsZero() {
		a.agent.stopTaskConfirmAt = c.Now()
	}
	rem := agentStopTaskConfirmTimeout - c.Now().Sub(a.agent.stopTaskConfirmAt)
	if rem > 0 {
		c.After(rem)
		return true
	}
	a.agent.stopTaskConfirmKey = ""
	a.agent.stopTaskConfirmAt = time.Time{}
	return false
}

// renderAgentStopTaskButton renders the inline Stop pill with a two-step
// confirmation step before invoking onConfirm.
func (a *app) renderAgentStopTaskButton(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	keyPrefix, confirmKey, hint string,
	padX, marginLeft float32, disableMotion bool, onConfirm func(),
) {
	btnH := float32(20)
	btnR := float32(6)
	fontSize := float32(10.5)
	if usesTouchControls(c) {
		btnH = 32
		btnR = btnH / 2
		fontSize = 11.5
		padX = max(padX, 10)
	}
	if a.agentStopTaskConfirming(c, confirmKey) {
		ui.Row(c.Key(keyPrefix+"-confirm-wrap")).Shrink(0).Gap(4).Margin(0, 0, 0, marginLeft).AlignItems(ui.Center).Children(func() {
			confirmBtn := ui.ButtonBase(c.Key(keyPrefix+"-confirm")).Height(btnH).Padding(0, padX).Radius(btnR).
				Center().Shrink(0).Background(p.Danger.Alpha(0.20)).Border(0.75, p.Danger.Alpha(0.55)).
				Label(tx.AgentStopTaskConfirmAction()).Tooltip(hint)
			if confirmBtn.Pressed() {
				confirmBtn.Background(p.Danger.Alpha(0.36))
			} else if touchHover(c, confirmBtn) {
				confirmBtn.Background(p.Danger.Alpha(0.28))
			}
			applyTouchPressScale(c, confirmBtn, 0.94, disableMotion)
			confirmBtn.Children(func() {
				ui.Text(c, tx.AgentStopTaskConfirmAction()).FontSize(fontSize).FontWeight(600).TextColor(p.DangerOnContainer).SingleLine()
			})
			confirmBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agent.stopTaskConfirmKey = ""
				a.agent.stopTaskConfirmAt = time.Time{}
				if onConfirm != nil {
					onConfirm()
				}
				c.Services().Invalidate()
			})

			cancelBtn := ui.ButtonBase(c.Key(keyPrefix+"-cancel")).Height(btnH).Padding(0, padX).Radius(btnR).
				Center().Shrink(0).Background(p.Hover).Label(tx.ServerCancel())
			if cancelBtn.Pressed() {
				cancelBtn.Background(p.Selected)
			} else if touchHover(c, cancelBtn) {
				cancelBtn.Background(p.Pressed)
			}
			applyTouchPressScale(c, cancelBtn, 0.94, disableMotion)
			cancelBtn.Children(func() {
				ui.Text(c, tx.ServerCancel()).FontSize(fontSize).FontWeight(500).TextColor(tones.Secondary).SingleLine()
			})
			cancelBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agent.stopTaskConfirmKey = ""
				a.agent.stopTaskConfirmAt = time.Time{}
				c.Services().Invalidate()
			})
		})
		return
	}

	stopBtn := ui.ButtonBase(c.Key(keyPrefix)).Height(btnH).Padding(0, padX).Margin(0, 0, 0, marginLeft).Radius(btnR).
		Center().Shrink(0).Background(p.DangerContainer).Label(tx.AgentStopTaskAction()).Tooltip(hint)
	if stopBtn.Pressed() {
		stopBtn.Background(p.Danger.Alpha(0.28))
	} else if touchHover(c, stopBtn) {
		stopBtn.Background(p.Danger.Alpha(0.20))
	}
	applyTouchPressScale(c, stopBtn, 0.94, disableMotion)
	stopBtn.Children(func() {
		ui.Text(c, tx.AgentStopTaskAction()).FontSize(fontSize).FontWeight(500).TextColor(p.DangerOnContainer).SingleLine()
	})
	stopBtn.OnClick(func() {
		a.touchHapticSelection(c)
		a.agent.stopTaskConfirmKey = confirmKey
		a.agent.stopTaskConfirmAt = c.Now()
		c.Services().Invalidate()
	})
}

func (a *app) renderAgentAssistantItem(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, pv *agentPaneView, blockID string, sv *agentSessionView, projectRoot string, item *agentRenderItem, turnHovered, isLatestTurn, terminalAnswer, reserveFooter bool) {
	mdOpts := a.agentMarkdownOptions(c, t, pv, blockID, projectRoot, tx, agentMarkdownChatStyle)
	itemKey := agentItemKey(item)
	msgCol := ui.Column(c.Key("msg-" + itemKey)).MinWidth(0).Gap(3)
	if pv != nil {
		if pv.itemBounds == nil {
			pv.itemBounds = make(map[string]ui.Rect)
		}
		pv.itemBounds[item.ID] = msgCol.Bounds()
	}
	msgCol.Children(func() {
		mdEl, streaming := a.renderAgentAssistantBody(c, t, p, tones, tx, pv, blockID, projectRoot, item, mdOpts)
		if pv != nil {
			if pv.citationMessageIDs == nil {
				pv.citationMessageIDs = make(map[uint64]string)
			}
			pv.citationMessageIDs[mdEl.ID()] = item.ID
			if pv.citationMessageElementIDs == nil {
				pv.citationMessageElementIDs = make(map[string][]uint64)
			}
			pv.citationMessageElementIDs[item.ID] = append(pv.citationMessageElementIDs[item.ID][:0], mdEl.ID())
			a.renderAgentCitationHighlight(c, p, pv, item.ID, mdEl.ID(), msgCol)
		}
		revealed := true
		if streaming {
			revealed = markdown.Revealed(mdEl)
		}
		if pv != nil && (!item.Completed || item.Status == "running" || !revealed) {
			pv.streamingActive = true
		}
		if item.DetailTruncated {
			sessID := ""
			if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
				sessID = blk.SessionID
			}
			a.renderAgentItemPullStatus(c, t, p, tones, tx, sessID, sv, item, "assistant-pull-"+itemKey)
		}
		a.renderAssistantTranslationOverlay(c, t, p, tones, tx, pv, blockID, sv, item, mdOpts)

		// Only the terminal assistant message of a turn owns the footer. When
		// one turn includes several final answers, repeating Copy/Fork/Ended
		// under each one makes a single turn look like several turns.
		if !reserveFooter {
			return
		}

		citCount := agentMemoryCitationCount(item.Citations)
		// Always reserve the 22pt footer slot so stream completion never shifts
		// content height by +25pt; keep buttons unmounted until revealed so
		// streaming messages expose no Copy/Fork controls prematurely.
		disableMotion := a.pillMotionDisabled(c)
		footReady := terminalAnswer && item.Completed && revealed
		if !footReady && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
			// On compact/short mobile viewports, skip the invisible 44pt touch footer
			// placeholder while streaming so live output stays visible right above the
			// composer (especially with the keyboard open or in landscape).
			return
		}
		touchControls := usesTouchControls(c)
		btnW, btnH := turnFooterActionSize(c)
		footGap := float32(3)
		actionGap := float32(1)
		if touchControls {
			footGap = 2
			actionGap = 0
		}
		footRow := ui.Row(c.Key("msg-foot-" + itemKey)).Gap(footGap).AlignItems(ui.Center).Wrap()
		if touchControls && footReady {
			footRow.MinHeight(btnH)
		} else {
			footRow.Height(btnH)
		}
		if !footReady {
			turnActionVisibility(footRow, "foot-vis", 0, true)
			footRow.Opacity(0).IgnoreInput(true).AccessHidden(true)
			return
		}
		copied := agentItemCopyState(c, sv, itemKey)
		footTarget := float32(0)
		if touchControls || turnHovered || copied || item.Status == "interrupted" || citCount > 0 || footRow.Hovered() {
			footTarget = 1
		} else if isLatestTurn {
			footTarget = 0.78
		}
		if vis := turnActionVisibility(footRow, "foot-vis", footTarget, disableMotion); vis < 0.999 {
			footRow.Opacity(vis)
		}
		footRow.Children(func() {
			ui.Row(c).Gap(actionGap).AlignItems(ui.Center).Shrink(0).Children(func() {
				renderTurnCopyButton(
					c, tones, p,
					"msg-copy-"+itemKey, "copy-swap-"+itemKey,
					tx.AgentCopyMessage(), tx.AgentCopiedMessage(), item.Text,
					copied, disableMotion, sv, itemKey,
				)

				sessID := ""
				engine := ""
				if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
					sessID = blk.SessionID
					engine = a.effectivePaneEngine(blk, pv)
				}
				if sessID != "" && agentTurnCanFork(sv, item) {
					forkKey := agentPendingOpKey(agentPendingFork, sessID)
					forkActive := a.agentPendingOpActive(c, forkKey)
					forkTarget := a.agentPendingOpDetail(forkKey)
					forkPending := forkActive && (forkTarget == item.TurnID || (forkTarget == "" && isLatestTurn))
					forkLabel := tx.AgentTurnForkAction()
					if forkPending {
						forkLabel = tx.AgentForkingAction()
					}
					forkBtn := ui.ButtonBase(c.Key("msg-fork-"+itemKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
						Label(forkLabel).Tooltip(forkLabel).Disabled(forkPending)
					styleTurnGhostAction(c, forkBtn, p, false, disableMotion)
					forkColor := tones.Secondary
					if touchHover(c, forkBtn) || forkBtn.Pressed() {
						forkColor = p.Text
					}
					forkBtn.Children(func() {
						if forkPending {
							renderPixelOrbitSpinner(c, 12.5, t.Dark, p, disableMotion)
							return
						}
						agentForkIcon.standardView(c, forkColor)
					})
					if !forkPending {
						turnID := item.TurnID
						forkBtn.OnClick(func() {
							a.touchHapticMedium(c)
							a.agentForkSession(sessID, turnID)
						})
					}
				}
				a.renderHoverTranslateActionButton(c, tones, p, tx, sessID, engine, sv, item, disableMotion)
			})

			if endMs := agentTurnEndMsFor(sv, item); endMs > 0 {
				endTime := time.UnixMilli(endMs).Local()
				full := endTime.Format("2006-01-02 15:04:05")
				ui.Text(c, tx.AgentTurnEndedAt(formatAgentSentTime(endMs, c.Now()))).FontSize(11).
					FontFeatures("tnum").TextColor(tones.Secondary).SingleLine().
					Tooltip(tx.AgentTurnEndedAt(full))
			}

			if citCount > 0 {
				a.renderAgentMemoryCitations(c, t, p, tones, tx, blockID, projectRoot, itemKey, citCount, item.Citations)
			}

			if item.Status == "interrupted" {
				intPill := ui.Box(c).Height(20).Padding(0, 8).Center()
				a.applyPillSurface(intPill, c, p, 10, false)
				intPill.Children(func() {
					ui.Text(c, tx.AgentTurnInterrupted()).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
				})
			}
		})
	})
}

// A running session can fork any completed turn. Only the turn that is
// currently producing output is excluded, because lastTurnId must reference a
// persisted, finished turn.
func agentTurnCanFork(sv *agentSessionView, item *agentRenderItem) bool {
	if sv == nil || item == nil {
		return false
	}
	turnID := strings.TrimSpace(item.TurnID)
	if turnID == "" || !item.Completed || item.Status == "running" {
		return false
	}
	activeTurnID := strings.TrimSpace(sv.activeTurnID)
	return activeTurnID == "" || turnID != activeTurnID
}

func (a *app) renderAgentComposer(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, pv *agentPaneView, sess agentsvc.Session, paneW float32) {
	if sess.IsProviderNativeSubagent() {
		a.renderAgentProviderSubagentBar(c, p, tones, tx, blk, sess, paneW)
		return
	}
	running := sess.HasActiveWork()
	effEngine := a.effectivePaneEngine(blk, pv)
	sessSID, _ := splitServerEntityID(sess.ID)
	if sessSID == localServerID {
		sessSID = a.blockWorkspaceServerID(blk)
	}
	effModel := pv.modelOverride
	if effModel == "" && effEngine == sess.EffectiveEngine() {
		effModel = sess.UserSelection.Model
	}
	effEffort := pv.effortOverride
	if effEffort == "" && effEngine == sess.EffectiveEngine() {
		effEffort = sess.UserSelection.Effort
	}
	shownEffort := effEffort
	if shownEffort == "" {
		shownEffort = a.defaultEffortForEngineModel(sessSID, effEngine, effModel)
	}
	effSandbox := pv.sandboxOverride
	if effSandbox == "" {
		if sess.RuntimeMode != "" {
			effSandbox = agentsvc.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			effSandbox = agentsvc.RuntimeModeFullAccess
		}
	}
	proj, hasProj := a.agentFindProject(sess.ProjectID)
	if !hasProj {
		proj, hasProj = a.agentPaneProject(blk)
	}

	colMaxW := a.agentChatColumnMaxWidth(paneW)
	sidePad := float32(16)
	padTop := float32(4)
	padBot := float32(12)
	if a.viewport.DockedComposer {
		padTop = 6
		padBot = 8
		if a.viewport.IsCompact() {
			sidePad = 12
		}
		if a.viewport.KeyboardOpen {
			padTop = 4
			padBot = 4
			if a.viewport.IsCompact() {
				sidePad = 10
			}
		}
	}
	lane := a.resolveAgentChatLane(c, blk, pv, paneW, sidePad, colMaxW)
	sideChatWidth := float32(0)
	if sess.IsSideChat() && a.isDesktopPlatform() && !a.viewport.DockedComposer {
		sideChatWidth = lane.Width
	}
	wrap := ui.Row(c.Key("composer-wrap-"+blk.ID)).Justify(ui.Center).Padding(padTop, sidePad+lane.InsetEnd, padBot, sidePad+lane.InsetStart).MinWidth(0)
	if a.viewport.DockedComposer {
		wrap.FillWidth().Shrink(0).PassThrough()
		if !a.viewport.IsCompactOrShort() {
			wrap.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 0.5}, tones.CardBorder.Alpha(0.55), 0)
			})
		}
	} else {
		wrap.Absolute().Left(0).Right(0).Bottom(0).ZIndex(20).PassThrough()
	}
	wrap.Draw(func(_ *ui.Painter, r ui.Rect) {
		if math.Abs(float64(pv.composerH-r.H)) > 0.5 {
			pv.composerH = r.H
			c.Invalidate()
		}
	})
	wrap.Children(func() {
		ui.Column(c).Grow(1).MaxWidth(colMaxW).MinWidth(0).Gap(8).Children(func() {
			var sv *agentSessionView
			if sess.ID != "" {
				sv = a.agent.ensureSessionView(sess.ID)
			}
			a.renderAgentDockedUserInput(c, t, p, tones, tx, blk, pv, sv)
			// Setup banners block the next send, so they sit just above the input
			// where the user reads and acts, instead of at the top of a long
			// transcript that scrolls out of view while the session is active.
			a.renderRuntimeSetupBanners(c, p, tones, tx, blk, effEngine, sessSID)
			a.renderComposerTranslationErrorBar(c, p, tones, tx, blk, pv)
			if sessSID == localServerID {
				if a.serverConnectionLost() {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				}
			} else if conn, ok := a.remoteConnSnapshot(sessSID); !ok || !conn.connected {
				if conn.connecting {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				} else {
					a.renderAgentNoticeBanner(c, p, "warning", tx.RemoteHostNotConnected(a.serverLabel(sessSID)))
				}
			}
			if sess.ID != "" && sess.BackgroundTaskCount > 0 && (sv == nil || sv.activeTurnID == "") {
				a.renderAgentBackgroundTasksBanner(c, t, p, tx, blk.ID, sess)
			}
			a.renderAgentMergeBackNotice(c, p, tones, tx, blk, sess)
			if sess.ID != "" {
				a.renderAgentSessionGoalLine(c, t, p, tones, tx, blk.ID, sv, sess)
			}
			a.renderAgentUnifiedComposer(
				c, t, p, tones, tx, blk, pv, proj, hasProj,
				effModel, shownEffort, effSandbox, running, false, sideChatWidth,
				func(text string) {
					a.agentSubmitOrSteer(blk.ID, agentPrepareSubmitText(pv, text))
				},
				func() {
					a.agentInterruptTurn(sess.ID)
				},
			)
		})
	})
}

// renderAgentBackgroundTasksBanner keeps finite background commands running
// after a turn settled visible above the composer with a one-click stop action.
func (a *app) renderAgentBackgroundTasksBanner(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, blkID string, sess agentsvc.Session) {
	statusColors := sidebarSessionStatusColors(t.Dark)
	stalled := sess.BackgroundTaskStalledSinceMs > 0
	bgColor := p.InfoContainer.Alpha(0.72)
	borderColor := p.Info.Alpha(0.30)
	textColor := p.InfoOnContainer
	bannerText := tx.AgentBackgroundTasksRunning(sess.BackgroundTaskCount)
	if stalled {
		if !c.WindowHidden() {
			c.After(time.Minute)
		}
		silentFor := max(time.Minute, c.Now().Sub(time.UnixMilli(sess.BackgroundTaskStalledSinceMs)))
		bgColor = p.WarningContainer.Alpha(0.82)
		borderColor = p.Warning.Alpha(0.35)
		textColor = p.WarningOnContainer
		bannerText = tx.AgentBackgroundTasksNoOutput(sess.BackgroundTaskCount, formatSidebarDuration(tx, silentFor))
	}
	row := ui.Row(c.Key("bg-tasks-banner-"+blkID)).FillWidth().MinHeight(36).Padding(6, 10).Gap(8).
		AlignItems(ui.Center).Radius(10).
		Background(bgColor).Border(0.5, borderColor)
	row.Children(func() {
		if stalled {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(statusColors.pending).Shrink(0)
		} else {
			renderPixelOrbitSpinner(c, 12, t.Dark, sidebarStatusSpritePalette(statusColors.running), a.agentMotionDisabled(c))
		}
		ui.Text(c, bannerText).FontSize(12).FontWeight(500).TextColor(textColor).Grow(1).MinWidth(0)
		btn := ui.ButtonBase(c.Key("bg-tasks-stop-"+blkID)).Height(workspaceControlSize(c, 24)).Padding(0, 10).Radius(12).Center().Shrink(0).
			Label(tx.AgentStop())
		if btn.Hovered() {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			ui.Text(c, tx.AgentStop()).FontSize(11.5).FontWeight(500).TextColor(textColor).SingleLine()
		})
		if btn.Clicked() {
			a.agentInterruptTurn(sess.ID)
		}
	})
}

const composerCursorDwell = 65 * time.Millisecond

type agentComposerCitation struct {
	start, end  int
	label       string
	text        string
	chromeWidth float32
}

// Snap an interior endpoint outward so mouse selections and word navigation
// never leave an editable caret within the serialized citation.
func (chip agentComposerCitation) selection(anchor, caret int) (int, int) {
	if anchor == caret && chip.start < caret && caret < chip.end {
		return chip.end, chip.end
	}
	from, to := min(anchor, caret), max(anchor, caret)
	if chip.start < from && from < chip.end {
		from = chip.start
	}
	if chip.start < to && to < chip.end {
		to = chip.end
	}
	if anchor > caret {
		return to, from
	}
	return from, to
}

func handleComposerCitationKey(k ui.TextKey, draft string, chips []agentComposerCitation) bool {
	text := k.Text()
	if text != draft {
		chips = make([]agentComposerCitation, 0, len(chips))
		for _, match := range collectAgentPromptReferences(text) {
			start, end := assistantCitationByteRangeToRune(text, match.start, match.end)
			chips = append(chips, agentComposerCitation{start: start, end: end})
		}
	}
	anchor, caret := k.Selection()
	for _, chip := range chips {
		from, to := chip.selection(anchor, caret)
		if from != anchor || to != caret {
			k.SetSelection(from, to)
			anchor, caret = from, to
		}
	}

	mods := k.Mods &^ ui.Shift
	if mods == 0 || mods == ui.Alt || mods == ui.Ctrl {
		extend := k.Mods&ui.Shift != 0
		word := mods != 0
		var runes []rune
		if word {
			runes = []rune(text)
		}
		for _, chip := range chips {
			after := caret == chip.end || word && caret > chip.end && composerCitationWordGap(runes[chip.end:caret])
			before := caret == chip.start || word && caret < chip.start && composerCitationWordGap(runes[caret:chip.start])
			switch k.Key {
			case ui.KeyLeft, ui.KeyRight:
				if anchor != caret && !extend {
					break
				}
				next := caret
				if k.Key == ui.KeyLeft && after {
					next = chip.start
				}
				if k.Key == ui.KeyRight && before {
					next = chip.end
				}
				if next != caret {
					if !extend {
						anchor = next
					}
					k.SetSelection(anchor, next)
					return true
				}
			case ui.KeyBackspace, ui.KeyDelete:
				if anchor == caret && (k.Key == ui.KeyBackspace && after ||
					k.Key == ui.KeyDelete && before) {
					// The editor deletes this selection as its normal, undoable edit.
					k.SetSelection(min(chip.start, caret), max(chip.end, caret))
					return false
				}
			}
		}
	}
	return false
}

func composerCitationWordGap(runes []rune) bool {
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			return false
		}
	}
	return true
}

func (a *app) renderAgentComposerCitations(
	c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, blk *UIBlock,
	pv *agentPaneView, body, in ui.Element,
) []agentComposerCitation {
	matches := collectAgentPromptReferences(pv.draft)
	if len(matches) == 0 {
		pv.composerCitationRects = pv.composerCitationRects[:0]
		return nil
	}

	const gap float32 = 3
	fontSize := a.contentFontSize()
	iconSize := min(float32(14), fontSize)
	maxWidth := float32(260)
	if width := in.Bounds().W; width > 0 {
		maxWidth = min(maxWidth, width)
	}
	metrics := (ui.Font{Family: t.Font, Size: fontSize}).Metrics()
	chips := make([]agentComposerCitation, 0, len(matches))
	anchor, caret := in.TextAnchorCaret()
	from, to := anchor, caret
	for _, match := range matches {
		start, end := assistantCitationByteRangeToRune(pv.draft, match.start, match.end)
		label := a.agentPromptReferenceLabel(tx, match)
		text := label
		chromeWidth := iconSize + gap
		if match.session == nil {
			chromeWidth = 2*iconSize + 3*gap
		} else {
			text = "· " + match.session.displayTitle(tx)
		}
		labelWidth, _ := c.MeasureText(0, ui.Span{Text: text, Size: fontSize, Weight: 500})
		width := min(maxWidth, chromeWidth+float32(math.Ceil(float64(labelWidth))))
		chip := agentComposerCitation{start: start, end: end, label: label, text: text, chromeWidth: chromeWidth}
		chips = append(chips, chip)
		from, to = chip.selection(from, to)
		// The first rune reserves the inline box. The serialized tail stays
		// in the draft and contributes neither visible text nor line height.
		in.TextRanges(
			ui.TextRange{Start: start, End: start + 1, ObjectWidth: width, ObjectHeight: metrics.Ascent, ObjectDescent: metrics.Descent},
			ui.TextRange{Start: start + 1, End: end, Size: 0.0001, Hidden: true},
		)
	}
	if from != anchor || to != caret {
		in.SetTextSelection(from, to)
	}

	// ButtonBase supplies keyboard focus and accessibility for both actions.
	// It takes its position from the previous layout and stays out of text flow.
	ink := p.AccentOnContainer
	bounds := body.LayoutBounds()
	inputBounds := in.LayoutBounds()
	for i, match := range matches {
		if i >= len(pv.composerCitationRects) {
			break
		}
		rect := pv.composerCitationRects[i]
		chip := chips[i]
		if rect.W < chip.chromeWidth || rect.H <= 0 {
			continue
		}
		label := chip.label
		key := blk.ID + "-" + strconv.Itoa(i)
		ui.Row(c.Key("composer-inline-citation-"+key)).
			Absolute().Left(inputBounds.X-bounds.X+rect.X).Top(inputBounds.Y-bounds.Y+rect.Y).Size(rect.W, rect.H).
			AlignItems(ui.Center).Gap(gap).ZIndex(1).Children(func() {
			link := ui.ButtonBase(c.Key("composer-citation-open-" + key)).
				FillHeight().MinWidth(0).Grow(1).Gap(gap).AlignItems(ui.Center).Radius(3).
				Cursor(ui.CursorPointer).Role(ui.RoleLink).Label(label)
			link.Children(func() {
				if match.session == nil {
					ui.Image(c, citationQuoteSVG).Size(iconSize, iconSize).Shrink(0).TextColor(ink)
				} else {
					engineBrandIcon(match.session.AgentType).drawView(c, iconSize, ink, 0, false).Shrink(0)
				}
				text := ui.Text(c, chip.text).FontSize(fontSize).FontWeight(500).TextColor(ink).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if link.Hovered() || link.FocusVisible() {
					text.Underline().UnderlineOffset(2)
				}
			})
			if match.session != nil {
				a.configureAgentSessionReferenceLink(link, match.session, label)
				return
			}
			link.Tooltip(label).OnClick(func() { a.agentRevealCitation(c, blk, pv, match.citation, nil) })

			editLabel := tx.AgentCitationAddComment()
			if assistantCitationComment(match.citation) != "" {
				editLabel = tx.AgentCitationEditComment()
			}
			edit := ui.ButtonBase(c.Key("composer-citation-comment-" + key)).
				Width(iconSize + gap).FillHeight().Shrink(0).Center().Radius(3).
				Cursor(ui.CursorPointer).Label(editLabel).Tooltip(editLabel)
			if edit.Hovered() || edit.FocusVisible() {
				edit.Background(p.Accent.Alpha(0.12))
			}
			edit.Children(func() {
				ui.Image(c, citationEditSVG).Size(iconSize-1, iconSize-1).TextColor(ink)
			})
			anchor := rect
			anchor.X, anchor.Y = in.LocalToWindow(rect.X, rect.Y)
			edit.OnClick(func() {
				pv.openAgentCitationComment(match.citation, chip.start, anchor)
				c.Invalidate()
			})
		})
	}

	in.Draw(func(_ *ui.Painter, inputBox ui.Rect) {
		changed := len(pv.composerCitationRects) != len(chips)
		pv.composerCitationRects = slices.Grow(pv.composerCitationRects[:0], len(chips))[:len(chips)]
		for i, chip := range chips {
			var bounds ui.Rect
			for _, rect := range in.TextRangeRects(chip.start, chip.start+1) {
				if rect.W > 1 {
					// Inactive panes can paint into a layer with a different origin.
					rect.X -= inputBox.X
					rect.Y -= inputBox.Y
					bounds = rect
					break
				}
			}
			if pv.composerCitationRects[i] != bounds {
				pv.composerCitationRects[i] = bounds
				changed = true
			}
		}
		if changed {
			c.Invalidate()
		}
	})
	return chips
}

func (a *app) renderAgentUnifiedComposer(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, hasProj bool,
	effModel, shownEffort, effSandbox string, running, isDraft bool,
	sideChatWidth float32,
	onSubmit func(string), onInterrupt func(),
) {
	disableMotion := a.agentMotionDisabled(c)
	touchTargets := usesTouchControls(c)
	shortKB := a.viewport.DockedComposer && a.viewport.IsShort() && a.viewport.KeyboardOpen
	compactKB := a.viewport.DockedComposer && a.viewport.IsCompact() && a.viewport.KeyboardOpen
	barHeight := workspaceControlSize(c, 30)
	iconTarget := workspaceControlSize(c, 28)
	if shortKB {
		barHeight = 36
		iconTarget = 36
	} else if compactKB {
		barHeight = 40
		iconTarget = 40
	}
	if !pv.composerFocused && strings.TrimSpace(pv.draft) == "" {
		pv.composerExpanded = false
	}
	_, winH := c.Size()
	availAboveKB := max(float32(0), winH-a.viewport.SafeTop-a.viewport.SafeBottom-44)
	surf := a.agentSurfaces(t, p)
	var sv *agentSessionView
	if blk != nil && blk.SessionID != "" {
		sv = a.agent.sessions[blk.SessionID]
	}
	fireSend := func(text string) {
		if !disableMotion {
			pv.lastSendAt = c.Now()
		} else {
			pv.lastSendAt = time.Time{}
		}
		onSubmit(text)
	}
	fireWithMode := func(text string, steerNow bool) {
		if !disableMotion {
			pv.lastSendAt = c.Now()
		} else {
			pv.lastSendAt = time.Time{}
		}
		a.agentSubmitOrSteerMode(blk.ID, agentPrepareSubmitText(pv, text), steerNow)
	}
	fireAlternate := func(text string) {
		fireWithMode(text, !a.defaultFollowUpSteer())
	}
	hasPendingReq := sv != nil && len(sv.pendingRequests) > 0
	if !isDraft && !hasPendingReq && !a.agent.paletteOpen && !c.FocusTakesText() &&
		blk != nil && sv != nil && len(sv.queuedTurns) > 0 {
		if win := a.ensureLayout().activeWindow(); win != nil && win.FocusedBlockID == blk.ID {
			steerFirst := func() {
				a.agentSteerFirstQueuedTurn(blk.ID)
			}
			c.OnWindowShortcut(ui.Cmd, ui.KeyEnter, steerFirst)
			if ui.Cmd != ui.Super {
				c.OnWindowShortcut(ui.Super, ui.KeyEnter, steerFirst)
			}
		}
	}
	groupGap := float32(7)
	if a.viewport.DockedComposer && a.viewport.KeyboardOpen {
		groupGap = 4
	}
	group := ui.Column(c.Key("composer-group-" + blk.ID)).FillWidth().Gap(groupGap).MinWidth(0)
	if sv != nil && len(sv.pendingRequests) > 0 {
		group.Draw(func(_ *ui.Painter, r ui.Rect) {
			if st := getAgentDeckUIState(a, blk.ID, false); st != nil {
				st.lastGroupBounds = r
			}
		})
	}
	a.drawAgentApprovalSparkBurst(c, t, p, blk.ID, group, disableMotion)
	group.Children(func() {
		var local *agentComposerSmartLocal
		var fileDragOver bool
		compactResting := a.mobileComposerCompactResting(c, group, blk, pv, sv, isDraft)
		card := workbench.ComposerCard(c.Key("composer-card-"+blk.ID), workbench.ComposerStyle{
			Radius:      16,
			Background:  surf.PopoverBg,
			BorderWidth: 0.75,
			BorderColor: tones.CardBorder,
			ShadowY:     4,
			ShadowBlur:  18,
			ShadowColor: ui.RGBA(0, 0, 0, .07),
		}, func(card ui.Element) {
			local = ui.Local(card, "composer-smart-state", func() agentComposerSmartLocal { return agentComposerSmartLocal{} })
			fileDragOver = a.handleAgentComposerDrop(c, blk.ID, card)
		})
		composerMorph := float32(1)
		cardRadius := float32(16)
		if !isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
			composerMorph = a.mobileComposerMorphProgress(c, card, compactResting, disableMotion)
			cardRadius = a.applyMobileComposerCardChrome(c, t, card, surf, tones, composerMorph)
		}
		if !disableMotion && !pv.lastSendAt.IsZero() {
			raw := c.Now().Sub(pv.lastSendAt).Seconds() / 0.22
			if raw >= 0 && raw < 1 {
				primary, secondary, tertiary := pixelAccents(t.Dark, p)
				u := float32(1 - math.Pow(1-raw, 3))
				fade := float32(1 - raw)
				energy := a.hd2dEnergyScale(c)
				if a.isOverdriveMotion(c) {
					if dx, dy, active := hd2dMicroShakeOffset(c.Now(), pv.lastSendAt, 1.15, disableMotion); active {
						card.Translate(dx, dy)
					}
				}
				c.AnimationFrame()
				card.DrawOver(func(pt *ui.Painter, r ui.Rect) {
					ox := r.X + r.W - 29
					oy := r.Y + r.H - 22
					drawHD2DShockwaveBurst(pt, ox, oy, float32(raw), max(0.88, energy*0.86), t.Dark, p)
					launchSparks := [6]struct {
						dx, dy, sz float32
						col        ui.Color
					}{
						{-10, -32, 2.5, primary},
						{-3, -42, 3.0, tertiary},
						{4, -38, 2.5, secondary},
						{-16, -26, 2.0, tertiary},
						{11, -30, 2.0, primary},
						{0, -48, 2.0, tertiary.Mix(ui.Hex("#ffffff"), 0.35)},
					}
					for _, sp := range launchSparks {
						x := float32(math.Round(float64(ox+sp.dx*u))) - sp.sz*0.5
						y := float32(math.Round(float64(oy+sp.dy*u))) - sp.sz*0.5
						pt.Fill(ui.Rect{X: x, Y: y, W: sp.sz, H: sp.sz}, sp.col.Alpha(0.92*fade), 0)
					}
				})
			} else {
				pv.lastSendAt = time.Time{}
			}
		} else if disableMotion && !pv.lastSendAt.IsZero() {
			pv.lastSendAt = time.Time{}
		}

		var trig agentComposerTrigger
		var trigItems []agentComposerPopupItem
		compactCapsuleInline := compactResting && composerMorph < 0.35

		card.Children(func() {
			a.renderAgentPendingRequestDeck(c, t, p, tones, tx, blk, pv, sv)
			a.renderAgentQueuedTurnsDeck(c, t, p, tones, surf, tx, blk, pv, sv, proj.RootPath, running, disableMotion)

			inputBody := ui.Column(c.Key("composer-body-"+blk.ID)).FillWidth().MinWidth(0).
				Padding(26, 14, 22, 14).Gap(10).Role(ui.RoleNone)
			if shortKB {
				inputBody.Padding(6, 10, 4, 10).Gap(2)
			} else if compactKB {
				inputBody.Padding(8, 12, 6, 12).Gap(3)
			} else if !isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
				padVTop := 4 + 6*composerMorph
				padVBot := 4 + 4*composerMorph
				padH := 4 + 8*composerMorph
				inputBody.Padding(padVTop, padH, padVBot, padH).Gap(4 * composerMorph)
			} else if touchTargets {
				inputBody.Padding(10, 12, 8, 12).Gap(4)
			}
			inputBody.ObserveInput(func(ev ui.InputEvent) {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					pv.composerPtrSettled = true
				}
			})
			inputBody.OnClick(func() {
				pv.composerPtrSettled = true
				pv.composerHandle.Focus(c)
			})
			ref, sessionDropped := ui.Drop[agentSessionReference](inputBody)
			_, sessionOver := ui.DragOver[agentSessionReference](inputBody)
			dragOver := fileDragOver || sessionOver
			inputBody.Children(func() {
				if dragOver {
					renderAgentComposerDropOverlay(c, p, surf, tx, sessionOver)
				}
				a.renderAgentComposerChips(c, p, tones, surf, tx, blk, pv, proj.RootPath)
				a.renderAgentComposerVoiceAndModalityNotices(c, p, surf, tx, blk, pv, effModel)

				offeredSuggestion := a.agentOfferedPromptSuggestion(blk, pv, sv, running, isDraft)
				basePlaceholder := tx.AgentComposerPlaceholder()
				if blk != nil && blk.SessionID != "" {
					if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsSideChat() {
						basePlaceholder = tx.AgentSideChatComposerPlaceholder()
					}
				} else if isDraftSideChatBlock(blk) {
					basePlaceholder = tx.AgentSideChatComposerPlaceholder()
				}
				placeholderText := basePlaceholder
				if offeredSuggestion != "" {
					placeholderText = offeredSuggestion
				}

				compactBtnSize := workspaceControlSize(c, 36)
				if shortKB {
					compactBtnSize = 36
				}

				renderAttachButton := func(size float32) {
					attachR := float32(7)
					if compactCapsuleInline {
						attachR = size / 2
					}
					attachBtn := ui.ButtonBase(c.Key("attach-btn-"+blk.ID)).
						Size(size, size).Radius(attachR).Center().Shrink(0).
						Label(tx.AgentAttachFiles()).Tooltip(tx.AgentAttachFiles())
					if attachBtn.Pressed() {
						attachBtn.Background(p.Pressed)
						if !disableMotion {
							attachBtn.Scale(0.96, 0.96)
						}
					} else if attachBtn.Hovered() {
						attachBtn.Background(surf.RowHover)
					}
					attachCol := tones.Secondary
					if len(pv.media) > 0 || len(pv.attachments) > 0 {
						attachCol = p.Accent
					}
					attachBtn.Children(func() {
						agentPaperclipIcon.standardView(c, attachCol)
					})
					a.bindPlatformAttachmentPicker(c, p, attachBtn, blk.ID)
				}

				renderTouchPlusButton := func(size float32) {
					if !a.useTouchUI(c) {
						return
					}
					plusBtn := ui.ButtonBase(c.Key("composer-plus-"+blk.ID)).
						Size(size, size).Radius(size / 2).Center().Shrink(0).
						Label(tx.AgentComposerActionsLabel()).Tooltip(tx.AgentComposerActionsLabel())
					if !compactCapsuleInline {
						plusBtn.Radius(7)
					}
					if plusBtn.Pressed() {
						plusBtn.Background(p.Pressed)
					} else if touchHover(c, plusBtn) {
						plusBtn.Background(surf.RowHover)
					}
					applyTouchPressScale(c, plusBtn, 0.92, disableMotion)
					plusBtn.Children(func() {
						newTabIcon.standardView(c, tones.Secondary)
					})
					insertTrigger := func(ch string) {
						prefix := ""
						if pv.draft != "" && !strings.HasSuffix(pv.draft, " ") && !strings.HasSuffix(pv.draft, "\n") {
							prefix = " "
						}
						pos := utf8.RuneCountInString(pv.draft)
						pv.pendingTextReplace = &agentPendingReplace{Start: pos, End: pos, Text: prefix + ch}
						pv.composerFocused = true
						pv.composerHandle.Focus(c)
						a.invalidateAllWindows()
					}
					if isPhoneWorkspace(c) {
						plusOpen := ui.Local(c.Root(), "composer-plus-open-"+blk.ID, func() bool { return false })
						plusBtn.OnClick(func() {
							a.touchHapticSelection(c)
							*plusOpen = !*plusOpen
						})
						phonePopoverOrSheet(c, "composer-plus-sheet-"+blk.ID, plusBtn, plusOpen, tx.AgentComposerActionsLabel(),
							surf.PopoverBg, surf.PopoverBorder, nil, func(panel ui.Element, _ bool) {
								type plusSheetAction struct {
									key   string
									badge string
									label string
									run   func()
								}
								acts := []plusSheetAction{
									{key: "mention", badge: "@", label: tx.AgentComposerMentionFile(), run: func() { insertTrigger("@") }},
									{key: "skill", badge: "$", label: tx.AgentComposerUseSkill(), run: func() { insertTrigger("$") }},
									{key: "slash", badge: "/", label: tx.AgentComposerSlashCommand(), run: func() { insertTrigger("/") }},
								}
								ui.Column(c).FillWidth().Gap(4).Padding(4, 0, 8, 0).Children(func() {
									for _, act := range acts {
										item := act
										row := ui.ButtonBase(c.Key("composer-plus-act-"+blk.ID+"-"+item.key)).
											FillWidth().Height(48).Padding(0, 14).Radius(12).Gap(12).
											AlignItems(ui.Center).Justify(ui.Start).
											Background(p.SurfaceSubtle).Border(0.5, p.Border).
											Label(item.label)
										if row.Pressed() {
											row.Background(p.Pressed)
										}
										applyTouchPressScale(c, row, 0.97, disableMotion)
										row.Children(func() {
											ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
												Background(p.Accent.Alpha(0.12)).Children(func() {
												ui.Text(c, item.badge).Font(a.monoFontFamily()).FontSize(13).FontWeight(700).TextColor(p.Accent).SingleLine()
											})
											ui.Text(c, item.label).FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
										})
										row.OnClick(func() {
											a.touchHapticSelection(c)
											*plusOpen = false
											item.run()
										})
									}
								})
							})
					} else {
						plusBtn.Menu(func(menu *ui.Menu) {
							if !a.isDesktopPlatform() {
								if menu.Item(tx.AgentAttachPhotos()).Chosen() {
									a.agentPickImages(blk.ID, false)
								}
								if menu.Item(tx.AgentAttachTakePhoto()).Chosen() {
									a.agentPickImages(blk.ID, true)
								}
								if menu.Item(tx.AgentAttachFiles()).Chosen() {
									a.agentOpenAttachmentPicker(blk.ID)
								}
							} else if menu.Item(tx.AgentAttachFiles()).Chosen() {
								a.agentOpenAttachmentPicker(blk.ID)
							}
							menu.Separator()
							if menu.Item("@  " + tx.AgentComposerMentionFile()).Chosen() {
								insertTrigger("@")
							}
							if menu.Item("$  " + tx.AgentComposerUseSkill()).Chosen() {
								insertTrigger("$")
							}
							if menu.Item("/  " + tx.AgentComposerSlashCommand()).Chosen() {
								insertTrigger("/")
							}
						})
					}
				}

				renderPrimarySendOrRunning := func(actionHeight float32, showSuggestionButtons bool, popupOpenNow bool) {
					hasContent := agentHasSendableContent(pv)
					if running {
						a.renderAgentRunningActionCluster(c, p, tx, blk, pv, local, actionHeight, hasContent, disableMotion, fireWithMode, onInterrupt)
						return
					}
					if showSuggestionButtons && offeredSuggestion != "" && !popupOpenNow {
						touchSug := usesTouchControls(c)
						pillH := float32(22)
						pillPadX := float32(7)
						pillRadius := float32(6)
						pillFontSize := float32(11)
						pillBg := surf.SegmentTrackBg
						pillBorder := tones.CardBorder
						pillTextCol := tones.Secondary
						if touchSug {
							// Fit cleanly inside the clipped composer toolbar row (often 36pt tall
							// while the soft keyboard is open) with rounded capsule styling.
							pillH = max(26, min(actionHeight-4, float32(30)))
							pillPadX = 10
							pillRadius = pillH / 2
							pillFontSize = 12
							pillBg = p.Accent.Alpha(0.11)
							pillBorder = p.Accent.Alpha(0.24)
							pillTextCol = p.Accent
						}
						acceptBtn := ui.ButtonBase(c.Key("composer-accept-suggestion-"+blk.ID)).
							Height(pillH).Padding(0, pillPadX).Radius(pillRadius).Center().Shrink(0).
							Border(0.75, pillBorder).Background(pillBg).
							Label(tx.AgentPromptSuggestionAcceptAction()).
							Tooltip(tx.AgentPromptSuggestionAcceptHint())
						if acceptBtn.Pressed() {
							acceptBtn.Background(p.Pressed)
						} else if touchHover(c, acceptBtn) {
							acceptBtn.Background(surf.RowHover)
						}
						applyTouchPressScale(c, acceptBtn, 0.96, disableMotion)
						acceptBtn.Children(func() {
							pillLabel := tx.AgentPromptSuggestionTabPill()
							if touchSug {
								pillLabel = tx.AgentPromptSuggestionTouchPill()
							}
							ui.Text(c, pillLabel).FontSize(pillFontSize).FontWeight(500).TextColor(pillTextCol).SingleLine()
						})
						suggested := offeredSuggestion
						acceptBtn.OnClick(func() {
							a.touchHapticSelection(c)
							pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: suggested}
							pv.composerHandle.Focus(c)
							a.invalidateAllWindows()
						})
						if touchSug && sv != nil && sv.promptSuggestion != nil && blk != nil && blk.SessionID != "" {
							sessID := blk.SessionID
							turnID := sv.promptSuggestion.TurnID
							dismissBtn := ui.ButtonBase(c.Key("composer-dismiss-suggestion-"+blk.ID)).
								Size(pillH, pillH).Radius(pillH / 2).Center().Shrink(0).
								Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
								Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
							if dismissBtn.Pressed() {
								dismissBtn.Background(p.Pressed)
							} else if touchHover(c, dismissBtn) {
								dismissBtn.Background(surf.RowHover)
							}
							applyTouchPressScale(c, dismissBtn, 0.92, disableMotion)
							dismissBtn.Children(func() { closeIcon.standardView(c, tones.Secondary) })
							dismissBtn.OnClick(func() {
								a.touchHapticLight(c)
								a.agentDismissPromptSuggestion(sessID, turnID)
								a.invalidateAllWindows()
							})
						}
					}
					canResume, resumeTurn := false, false
					if !isDraft {
						canResume, resumeTurn, _ = a.agentSessionResumeState(blk, sv)
					}
					composerEngine := a.effectivePaneEngine(blk, pv)
					composerSID := a.blockWorkspaceServerID(blk)
					if composerSID == localServerID && hasProj && proj.ID != "" {
						composerSID, _ = splitServerEntityID(proj.ID)
					}
					sendBlockReason := a.agentAntigravitySendBlockReason(tx, composerSID, composerEngine, effModel)
					_, isSideChatDraft := parseAgentSideChatCommand(pv.draft)
					blockedByProvider := sendBlockReason != "" && !isSideChatDraft

					resourcePaused := false
					if blk != nil && blk.SessionID != "" {
						resourceSession, _ := a.agentFindSession(blk.SessionID)
						resourcePaused = resourceSession.ResourcePaused()
					}
					showContinue := canResume && (!hasContent || resourcePaused)
					var btnEnabled bool
					btnLabel := tx.AgentSend()
					btnTooltip := tx.AgentSend() + agentComposerSubmitHint(c)
					if showContinue {
						btnEnabled = (resourcePaused || !blockedByProvider) && !pv.creatingSession && (sv == nil || (!sv.hydrating && sv.rewindInFlight == 0 && len(sv.queueOpInFlight) == 0))
						btnLabel = tx.AgentContinue()
						if resourcePaused {
							btnTooltip = tx.ResourceLimitResume()
						} else if blockedByProvider {
							btnTooltip = sendBlockReason
						} else if resumeTurn {
							btnTooltip = tx.AgentContinueTooltip()
						} else {
							btnTooltip = tx.AgentResumeQueueTooltip()
						}
					} else {
						btnEnabled = hasContent && !pv.creatingSession && !blockedByProvider && !resourcePaused
						if blockedByProvider {
							btnTooltip = sendBlockReason
						}
					}
					fg := surf.SendDisabledFg
					if btnEnabled {
						fg = p.AccentOnSolid
					}
					sendBtn := ui.ButtonBase(c.Key("composer-send-"+blk.ID)).Size(actionHeight, actionHeight).Radius(actionHeight / 2).
						Center().Shrink(0).Label(btnLabel).
						Tooltip(btnTooltip).Disabled(!btnEnabled)
					visualSize := actionHeight
					if compactCapsuleInline && actionHeight > 36 {
						visualSize = 36
					}
					activeBg := p.Accent
					if btnEnabled {
						if sendBtn.Pressed() {
							activeBg = p.Accent.Alpha(0.85)
						} else if sendBtn.Hovered() {
							activeBg = p.Accent.Alpha(0.92)
						}
					}
					var sendReady float32
					if disableMotion {
						sendReady = sendBtn.Jump("send-ready", boolToFloat(btnEnabled))
					} else {
						sendReady = sendBtn.AnimateTo("send-ready", boolToFloat(btnEnabled), ui.Animation{Duration: 150 * time.Millisecond, Ease: motionEaseOut})
					}
					liveBg := surf.SendDisabledBg.Mix(activeBg, sendReady)
					if btnEnabled {
						applyInteractivePressScale(c, sendBtn, 0.94, 0.92, disableMotion)
					}
					if btnEnabled && !sendBtn.Pressed() && !disableMotion && !pv.lastSendAt.IsZero() {
						ms := c.Now().Sub(pv.lastSendAt).Seconds() * 1000
						if ms >= 0 && ms < 210 {
							// Smooth eased rebound (replaces piecewise linear kinks).
							u := motionEaseBackOut(float32(ms / 210))
							sc := 0.93 + 0.07*u
							sendBtn.Scale(sc, sc)
							c.AnimationFrame()
						}
					}
					renderSendIcon := func() {
						if showContinue {
							applyIconSwapTransition(c, agentPlayIcon.standardView(c, fg)).Translate(0.5, 0)
						} else {
							applyIconSwapTransition(c, agentSendIcon.standardView(c, fg))
						}
					}
					if visualSize < actionHeight {
						sendBtn.Children(func() {
							circle := ui.Box(c).Size(visualSize, visualSize).Radius(visualSize / 2).Center().Background(liveBg)
							if !btnEnabled {
								if a.material == 0 {
									circle.Border(0.5, tones.CardBorder)
								}
							} else {
								circle.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
							}
							circle.Children(renderSendIcon)
						})
					} else {
						sendBtn.Background(liveBg)
						if !btnEnabled {
							if a.material == 0 {
								sendBtn.Border(0.5, tones.CardBorder)
							}
						} else {
							sendBtn.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
						}
						sendBtn.Children(renderSendIcon)
					}
					continuePrompt := tx.AgentContinuePrompt()
					sendBtn.OnClick(func() {
						if !btnEnabled {
							return
						}
						a.touchHapticMedium(c)
						if showContinue {
							if !disableMotion {
								pv.lastSendAt = c.Now()
							} else {
								pv.lastSendAt = time.Time{}
							}
							a.agentResumeSession(blk.ID, continuePrompt)
							return
						}
						if pv.transBusy {
							return
						}
						text := pv.draft
						fireSend(text)
					})
				}

				var popupOpen bool
				voiceDictating := a.agentVoiceIsDictating(blk.ID)
				voiceLocked := a.agentVoiceBlocksSubmission(blk.ID)
				inputRowGap := float32(6)
				if compactCapsuleInline {
					inputRowGap = 2
				}
				inputRow := ui.Row(c.Key("composer-input-row-"+blk.ID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(inputRowGap)
				inputRow.Children(func() {
					if compactCapsuleInline && voiceDictating {
						a.renderMobileDictationToolbar(c, t, p, surf, tones, tx, blk, compactBtnSize, disableMotion)
						return
					}
					if compactCapsuleInline {
						renderAttachButton(compactBtnSize)
					}
					if r := pv.pendingTextReplace; r != nil && r.HasPre && pv.draft == r.PostText {
						pv.draft = r.PreText
					}
					inSlot := ui.Row(c.Key("composer-in-slot-" + blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Clip()
					if compactCapsuleInline {
						inSlot.Height(compactBtnSize)
					}
					inSlot.Children(func() {
						inPlaceholder := placeholderText
						if compactCapsuleInline {
							// Render a strictly single-line, vertically centered, ellipsized
							// placeholder overlay below so multiline TextArea placeholder
							// wrapping can never slice a second line in half at rest.
							inPlaceholder = ""
						}
						in := ui.TextAreaBase(c.Key("composer-in-"+blk.ID), &pv.draft).
							Bind(&pv.composerHandle).
							FocusBind(&pv.composerFocused, true).
							ReadOnly(voiceLocked).
							Grow(1).MinWidth(0).
							FontSize(a.contentFontSize()).TextColor(p.Text).
							Placeholder(inPlaceholder).PlaceholderColor(tones.Tertiary).
							// Keep the accessible field label on the base placeholder even
							// while a suggestion is shown as ghost text; the suggestion has
							// its own accept control and would otherwise replace the field
							// name for assistive tech.
							Label(basePlaceholder)
						if r := pv.pendingTextReplace; r != nil {
							pv.pendingTextReplace = nil
							in.ReplaceText(r.Start, r.End, r.Text)
							offeredSuggestion = a.agentOfferedPromptSuggestion(blk, pv, sv, running, isDraft)
						}
						if !voiceLocked && (in.Focused() || pv.composerSelTracked) {
							anchor, caret := in.TextAnchorCaret()
							start := min(anchor, caret)
							end := max(anchor, caret)
							nRunes := utf8.RuneCountInString(pv.draft)
							pv.composerSelStart = max(0, min(start, nRunes))
							pv.composerSelEnd = max(pv.composerSelStart, min(end, nRunes))
							if in.Focused() {
								pv.composerSelTracked = true
							}
						}
						if sessionDropped {
							_, caret := in.TextAnchorCaret()
							insertAgentSessionReference(in, pv.draft, caret, ref)
							pv.composerHandle.Focus(c)
						}
						chips := a.renderAgentComposerCitations(c, t, p, tx, blk, pv, inSlot, in)
						citationDraft := pv.draft
						in.OnPaste(a.handleAgentComposerPaste(c, blk))
						if isDraft {
							if shortKB {
								in.Lines(1, 3).MinHeight(26)
							} else {
								in.Lines(2, 7).MinHeight(workspaceControlSize(c, 46))
							}
							pv.cosmos.ObserveDraft(c.Now(), len(pv.draft), disableMotion)
						} else if compactCapsuleInline {
							in.Lines(1, 1).MinHeight(compactBtnSize)
						} else if a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
							if pv.composerExpanded {
								switch {
								case shortKB:
									in.Lines(3, 5).MinHeight(52)
								case a.viewport.KeyboardOpen && availAboveKB < 370:
									in.Lines(5, 7).MinHeight(96)
								case a.viewport.KeyboardOpen:
									in.Lines(6, 9).MinHeight(118)
								default:
									in.Lines(6, 12).MinHeight(120)
								}
							} else {
								var baseMinH float32
								var maxLines int
								switch {
								case shortKB || (a.viewport.KeyboardOpen && availAboveKB < 220):
									baseMinH, maxLines = 24, 2
								case a.viewport.IsShort():
									baseMinH, maxLines = 26, 3
								case a.viewport.KeyboardOpen && availAboveKB < 370:
									baseMinH, maxLines = 26, 3
								case a.viewport.KeyboardOpen:
									baseMinH, maxLines = 26, 4
								default:
									baseMinH, maxLines = 28, 5
								}
								// When a multiline prompt suggestion is rendered as placeholder
								// ghost text while draft is empty, TextAreaBase measures only 1
								// line for draft=="". Reserve the wrapped placeholder height so
								// line 2 never overflows onto the toolbar row below.
								if offeredSuggestion != "" && pv.draft == "" {
									estW := inSlot.LayoutBounds().W
									if estW < 120 {
										winW, _ := c.Size()
										estW = max(200, winW-48)
									}
									_, phH := c.MeasureText(estW, ui.Span{Text: offeredSuggestion, Size: a.contentFontSize()})
									maxPhH := float32(66)
									if shortKB || a.viewport.KeyboardOpen {
										maxPhH = 50
									}
									baseMinH = max(baseMinH, min(phH+8, maxPhH))
								}
								in.Lines(1, maxLines).MinHeight(baseMinH)
							}
						} else {
							in.Lines(1, 8).MinHeight(workspaceControlSize(c, 34))
						}

						if compactCapsuleInline && pv.draft == "" {
							phSize := min(a.contentFontSize(), float32(15))
							ui.Row(c.Key("composer-compact-ph-"+blk.ID)).Absolute().Fill().
								AlignItems(ui.Center).IgnoreInput(true).Children(func() {
								ui.Text(c, placeholderText).FontSize(phSize).TextColor(tones.Tertiary).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							})
						}

						composerCursor := ui.CursorDefault
						if effectiveNoHover(c) || !inputBody.Hovered() {
							pv.composerPtrOver = false
							pv.composerPtrSettled = false
						} else if !pv.composerPtrSettled {
							px, py, ok := inputBody.PointerPosition()
							now := c.Now()
							if !pv.composerPtrOver {
								pv.composerPtrOver = true
								pv.composerPtrX = px
								pv.composerPtrY = py
								pv.composerPtrMovedAt = now
								c.After(composerCursorDwell)
							} else {
								dx := px - pv.composerPtrX
								dy := py - pv.composerPtrY
								if ok && dx*dx+dy*dy > 3.5*3.5 {
									pv.composerPtrX = px
									pv.composerPtrY = py
									pv.composerPtrMovedAt = now
									c.After(composerCursorDwell)
								} else if elapsed := now.Sub(pv.composerPtrMovedAt); elapsed >= composerCursorDwell {
									pv.composerPtrSettled = true
								} else {
									c.After(composerCursorDwell - elapsed)
								}
							}
						}
						if in.Pressed() {
							pv.composerPtrSettled = true
						}
						if pv.composerPtrSettled {
							composerCursor = ui.CursorText
						}
						inputBody.Cursor(composerCursor)
						in.Cursor(composerCursor)

						focusStrength := float32(0)
						if dragOver {
							focusStrength = 1.0
							if in.Focused() {
								inputBody.KeepFocus()
							}
						} else if in.Focused() {
							focusStrength = 0.68
							inputBody.KeepFocus()
						}
						applyHD2DCrystalRim(card, t.Dark, c.Preferences().HighContrast, p, cardRadius, focusStrength)
						if focusStrength > 0 && !c.Preferences().HighContrast {
							primary, _, tertiary := pixelAccents(t.Dark, p)
							card.Draw(func(pt *ui.Painter, r ui.Rect) {
								glowAlpha := mapBoolFloat(t.Dark, 0.14, 0.08) * focusStrength
								pt.Clip(r, cardRadius, func() {
									drawHD2DGlow(pt, r.X+22, r.Y+16, 46, primary, glowAlpha)
									drawHD2DGlow(pt, r.X+r.W-24, r.Y+r.H-16, 46, tertiary, glowAlpha)
									inset := ui.Rect{X: r.X + 4, Y: r.Y + 4, W: max(0, r.W-8), H: max(0, r.H-8)}
									drawPixelCornerBrackets(pt, inset, 6, 1, tertiary.Alpha(0.28*focusStrength))
								})
							})
						}

						if !voiceLocked {
							trig, trigItems = a.syncAgentComposerTrigger(blk, pv, proj, hasProj, effModel, shownEffort, tx, local, in)
							popupOpen = trig.kind != ""
							a.renderAgentComposerSkillPreview(c, t, p, tones, tx, blk, pv, proj, hasProj, in, inSlot, popupOpen, local)
						}

						in.OnTextKey(func(k ui.TextKey) bool {
							if len(chips) > 0 && handleComposerCitationKey(k, citationDraft, chips) {
								return true
							}
							if a.agentVoiceBlocksSubmission(blk.ID) {
								if k.Key == ui.KeyEscape {
									if a.agentVoiceIsDictating(blk.ID) {
										a.agentCancelVoiceDictation(blk.ID)
									} else {
										a.agentCancelVoiceRecord(blk.ID)
									}
									return true
								}
								if agentComposerSubmitKey(k, touchTargets) || agentComposerAlternateSubmitKey(k, touchTargets) {
									if a.agentVoiceDictationPhase(blk.ID) == voicePhaseRecording {
										a.agentFinishVoiceDictation(blk.ID)
									} else if a.agentVoiceIsRecording(blk.ID) {
										a.agentFinishVoiceRecord(blk.ID)
									}
									return true
								}
								return true
							}
							if k.Key == ui.KeyEscape {
								if popupOpen {
									local.dismiss(trig)
									pv.composerTriggerKind = ""
									pv.composerTriggerIdx = 0
									pv.composerTriggerShown = ""
									return true
								}
								if pv.skillCard.open {
									pv.skillCard.closeAtPointer()
									local.skillCardHovered = false
									return true
								}
								if running && onInterrupt != nil {
									// Never silently abort an active turn when the user is drafting a follow-up message.
									if strings.TrimSpace(k.Text()) == "" {
										onInterrupt()
									}
									return true
								}
								if k.Mods == 0 && !running && offeredSuggestion != "" && k.Text() == "" && sv != nil && sv.promptSuggestion != nil {
									a.agentDismissPromptSuggestion(blk.SessionID, sv.promptSuggestion.TurnID)
									k.SetText("")
									return true
								}
								if k.Mods == 0 && !running && strings.TrimSpace(k.Text()) == "" && isDraftSideChatBlock(blk) && a.isUntouchedDraftSideChat(blk) {
									if rpID := a.rightPanelOwningSubBlock(blk.ID); rpID != "" {
										if rp := a.rightPanels[rpID]; rp != nil {
											for _, s := range rp.surfaces {
												if s.SubBlockID == blk.ID {
													a.closeRightPanelSurface(rpID, rp, s.ID)
													return true
												}
											}
										}
									}
								}
								return false
							}
							if popupOpen && k.Mods == 0 {
								switch k.Key {
								case ui.KeyUp:
									if len(trigItems) > 0 {
										pv.composerTriggerIdx = (pv.composerTriggerIdx - 1 + len(trigItems)) % len(trigItems)
									}
									return true
								case ui.KeyDown:
									if len(trigItems) > 0 {
										pv.composerTriggerIdx = (pv.composerTriggerIdx + 1) % len(trigItems)
									}
									return true
								case ui.KeyTab, ui.KeyEnter:
									if touchTargets && k.Key == ui.KeyEnter {
										return false
									}
									if len(trigItems) > 0 {
										chosen := trigItems[pv.composerTriggerIdx]
										if chosen.kind == "/" && chosen.providerSlash == "" && chosen.slashID != agentSlashBtw && chosen.slashID != agentSlashGoal && chosen.slashID != agentSlashOrchestrator && chosen.slashID != agentSlashOrc && chosen.slashID != agentSlashSwarm {
											k.SetText("")
											pv.draft = ""
										}
										a.acceptAgentComposerPopupItem(c, blk, pv, proj, effModel, shownEffort, effSandbox, trig, chosen, true)
									}
									return true
								}
							}
							if !popupOpen && k.Key == ui.KeyTab && k.Mods == 0 && offeredSuggestion != "" && k.Text() == "" {
								pv.pendingTextReplace = nil
								k.SetText(offeredSuggestion)
								pv.draft = offeredSuggestion
								return true
							}
							composerEngine := a.effectivePaneEngine(blk, pv)
							composerSID := a.blockWorkspaceServerID(blk)
							if composerSID == localServerID && hasProj && proj.ID != "" {
								composerSID, _ = splitServerEntityID(proj.ID)
							}
							composerSendBlockReason := a.agentAntigravitySendBlockReason(tx, composerSID, composerEngine, effModel)
							if agentComposerAlternateSubmitKey(k, touchTargets) {
								if hasPendingReq {
									return false
								}
								text := k.Text()
								hasContent := strings.TrimSpace(text) != "" || len(pv.media) > 0 || len(pv.attachments) > 0 || len(pv.selectedSkills) > 0 || len(pv.mentions) > 0
								if pv.creatingSession || pv.transBusy {
									return true
								}
								_, sideChat := parseAgentSideChatCommand(text)
								if composerSendBlockReason != "" && !sideChat {
									return true
								}
								if !hasContent {
									if !isDraft && sv != nil && len(sv.queuedTurns) > 0 {
										a.agentSteerFirstQueuedTurn(blk.ID)
									}
									return true
								}
								if running && !isDraft {
									fireAlternate(text)
								} else {
									fireSend(text)
								}
								return true
							}
							if agentComposerSubmitKey(k, touchTargets) {
								text := k.Text()
								hasContent := strings.TrimSpace(text) != "" || len(pv.media) > 0 || len(pv.attachments) > 0 || len(pv.selectedSkills) > 0 || len(pv.mentions) > 0
								if !hasContent || pv.creatingSession || pv.transBusy {
									return true
								}
								_, sideChat := parseAgentSideChatCommand(text)
								if composerSendBlockReason != "" && !sideChat {
									return true
								}
								fireSend(text)
								return true
							}
							return false
						})
					})

					if compactCapsuleInline {
						if agentVoiceSupported() || a.agentVoiceDictationSupported() {
							voiceLbl := tx.AgentVoiceRecord()
							if !a.isDesktopPlatform() {
								voiceLbl = a.agentMobileVoiceLabel(tx)
							}
							voiceBtn := ui.ButtonBase(c.Key("voice-btn-"+blk.ID)).
								Size(compactBtnSize, compactBtnSize).Radius(compactBtnSize / 2).Center().Shrink(0).
								Label(voiceLbl).Tooltip(voiceLbl)
							if voiceBtn.Pressed() {
								voiceBtn.Background(p.Pressed)
							}
							applyTouchPressScale(c, voiceBtn, 0.92, disableMotion)
							voiceBtn.Children(func() {
								agentMicIcon.standardView(c, tones.Secondary)
							})
							voiceBtn.OnClick(func() {
								a.touchHapticSelection(c)
								if !a.isDesktopPlatform() {
									a.agentToggleMobileVoice(blk.ID)
								} else {
									a.agentToggleVoiceRecord(blk.ID)
								}
							})
						}
						renderPrimarySendOrRunning(compactBtnSize, false, popupOpen)
					}
				})

				if !compactCapsuleInline {
					barOpacity := float32(1)
					barShownH := barHeight
					if !isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() && composerMorph < 0.999 {
						barShownH = max(1, barHeight*composerMorph)
						barOpacity = max(float32(0), min(float32(1), (composerMorph-0.35)/0.65))
					}
					barRow := ui.Row(c.Key("composer-bar-" + blk.ID)).FillWidth().Height(barShownH).Shrink(0).Gap(6).
						AlignItems(ui.Center).MinWidth(0).Clip()
					if barOpacity < 0.999 {
						barRow.Opacity(barOpacity)
					}
					barRow.Children(func() {
						if a.agentVoiceIsDictating(blk.ID) {
							a.renderMobileDictationToolbar(c, t, p, surf, tones, tx, blk, barHeight, disableMotion)
							return
						}
						if a.agentVoiceIsRecording(blk.ID) {
							a.renderAgentVoiceRecordingBar(c, p, surf, tones, tx, blk, barHeight, disableMotion)
							return
						}

						renderTouchPlusButton(iconTarget)
						renderAttachButton(iconTarget)

						showExpandToggle := !isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() &&
							(pv.composerExpanded || strings.Count(pv.draft, "\n") >= 2 || utf8.RuneCountInString(pv.draft) >= 72)
						if showExpandToggle {
							expLabel := tx.AgentComposerExpandInput()
							if pv.composerExpanded {
								expLabel = tx.AgentComposerCollapseInput()
							}
							expBtn := ui.ButtonBase(c.Key("composer-expand-"+blk.ID)).
								Size(iconTarget, iconTarget).Radius(7).Center().Shrink(0).
								Label(expLabel).Tooltip(expLabel)
							expBtn.KeepFocus()
							if expBtn.Pressed() {
								expBtn.Background(p.Pressed)
							} else if pv.composerExpanded {
								expBtn.Background(p.Accent.Alpha(0.14))
							} else if expBtn.Hovered() {
								expBtn.Background(surf.RowHover)
							}
							expCol := tones.Secondary
							if pv.composerExpanded {
								expCol = p.Accent
							}
							expBtn.Children(func() {
								if pv.composerExpanded {
									unzoomIcon.standardView(c, expCol)
								} else {
									zoomIcon.standardView(c, expCol)
								}
							})
							expBtn.OnClick(func() {
								a.touchHapticSelection(c)
								pv.composerExpanded = !pv.composerExpanded
								if pv.composerExpanded {
									if qst := a.getAgentQueueDeckState(blk.ID, false); qst != nil {
										qst.mobileExpanded = false
									}
								}
							})
						}

						if agentVoiceSupported() || a.agentVoiceDictationSupported() {
							voiceLbl := tx.AgentVoiceRecord()
							if !a.isDesktopPlatform() {
								voiceLbl = a.agentMobileVoiceLabel(tx)
							}
							voiceBtn := ui.ButtonBase(c.Key("voice-btn-"+blk.ID)).
								Size(iconTarget, iconTarget).Radius(7).Center().Shrink(0).
								Label(voiceLbl).Tooltip(voiceLbl)
							if voiceBtn.Pressed() {
								voiceBtn.Background(p.Pressed)
								if !disableMotion {
									voiceBtn.Scale(0.96, 0.96)
								}
							} else if voiceBtn.Hovered() {
								voiceBtn.Background(surf.RowHover)
							}
							voiceBtn.Children(func() {
								agentMicIcon.standardView(c, tones.Secondary)
							})
							voiceBtn.OnClick(func() {
								if !a.isDesktopPlatform() {
									a.touchHapticSelection(c)
									a.agentToggleMobileVoice(blk.ID)
								} else {
									a.agentToggleVoiceRecord(blk.ID)
								}
							})
						}

						ui.Box(c).Grow(1).MinWidth(4)

						if shortKB {
							hideKB := ui.ButtonBase(c.Key("composer-dismiss-kb-"+blk.ID)).
								Size(iconTarget, iconTarget).Radius(8).Center().Shrink(0).
								Background(p.SurfaceSubtle).
								Label(tx.AgentHideKeyboard()).Tooltip(tx.AgentHideKeyboard())
							if hideKB.Pressed() {
								hideKB.Background(p.Pressed)
							}
							hideKB.Children(func() {
								renderAgentDisclosureChevron(c, 12, 1, 90, tones.Secondary)
							})
							hideKB.OnClick(func() {
								a.touchHapticLight(c)
								a.blurFocusedInputs(c)
							})
						}

						renderPrimarySendOrRunning(barHeight, true, popupOpen)
					})
				}
			})
		})

		a.renderAgentComposerTriggerPopup(c, t, p, tones, tx, blk, pv, proj, effModel, shownEffort, effSandbox, card, local, trig, trigItems)
		if !isDraft && blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && agentSupportsNativeReview(sess.EffectiveEngine()) {
				m := uiMetrics(a.density == 1)
				a.renderAgentReviewPopover(c, t, p, tones, m, tx, pv, sess, card)
			}
		}
		if !shortKB && !compactCapsuleInline {
			ctxMorph := ui.Column(c.Key("composer-ctx-morph-" + blk.ID)).FillWidth()
			if !isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() && composerMorph < 0.999 {
				stripAlpha := max(float32(0), min(float32(1), (composerMorph-0.35)/0.65))
				stripH := max(float32(1), (a.composerMetaControlHeight(c)+6)*composerMorph)
				ctxMorph.Height(stripH).Opacity(stripAlpha).Clip()
			}
			ctxMorph.Children(func() {
				a.renderAgentBottomContextStrip(c, t, p, tones, tx, blk, pv, sv, proj, hasProj, effModel, shownEffort, effSandbox, sideChatWidth)
			})
		}
		a.renderAgentCitationCommentEditor(c, t, p, tones, tx, blk, pv, group, fireSend)
		a.syncComposerDraftForPane(blk, pv)
	})
}

func (a *app) renderAgentBottomContextStrip(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sv *agentSessionView, proj agentsvc.Project, hasProj bool,
	effModel, shownEffort, effSandbox string, sideChatWidth float32,
) {
	disableMotion := a.agentMotionDisabled(c)
	surf := a.agentSurfaces(t, p)
	isFast := a.agentPaneFastMode(pv)
	branch, isRepo := a.agentGitBranchForProject(proj)
	isSideChat := false
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			isSideChat = sess.IsHiddenChild()
		}
	}
	showFolderSelect := !isSideChat && (hasProj || len(a.agentUserProjects()) > 0 || a.hasRemoteHosts())
	sideChatRow := sideChatWidth > 0
	// Reserve room for the model name before showing secondary labels in the side pane.
	compactSideChat := sideChatRow && sideChatWidth < 390
	iconOnlyBranch := sideChatRow && sideChatWidth < 280

	metaChildren := func() {
		compactDocked := a.viewport.DockedComposer && a.viewport.IsCompact()
		metaCtrlH := a.composerMetaControlHeight(c)
		leftGap := float32(0)
		if compactDocked {
			leftGap = 2
		}
		leftMeta := ui.Row(c.Key("composer-meta-left-" + blk.ID)).GapX(leftGap).GapY(2).
			AlignItems(ui.Center).MinWidth(0).Shrink(1)
		if sideChatRow {
			leftMeta.Shrink(0)
		} else if !a.viewport.DockedComposer {
			leftMeta.Wrap()
		}
		leftMeta.Children(func() {
			if showFolderSelect {
				a.agentBottomProjectSelect(c.Key("composer-folder-"+blk.ID), t, p, tones, tx, &pv.projectPickerVal, proj)
			}
			if (isRepo && branch != "") || len(proj.TrackedRepos) >= 2 {
				if showFolderSelect && !compactDocked {
					ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
				canSwitchBranch := !isSideChat && !proj.IsCreation()
				if canSwitchBranch {
					availW := pv.chatPaneBounds.W
					if sideChatWidth > 0 {
						availW = sideChatWidth
					}
					a.renderComposerWorktreeControls(c, t, p, tones, surf, tx, blk, pv, proj, branch, metaCtrlH, compactDocked, sideChatRow, iconOnlyBranch, availW)
				} else {
					branchMaxW := float32(150)
					branchPadX := float32(4)
					branchGap := float32(3)
					branchEl := ui.Row(c.Key("composer-branch-" + blk.ID)).Height(metaCtrlH).AlignItems(ui.Center).MinWidth(0).
						Label(branch).Tooltip(tx.AgentGitBranchTooltip(branch))
					if compactDocked || sideChatRow {
						branchMaxW = 62
						branchPadX = 3
						branchGap = 2
						branchEl.Shrink(0)
					} else {
						branchEl.Shrink(1)
					}
					branchEl.Padding(0, branchPadX).Radius(6).Gap(branchGap).Children(func() {
						agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
						if !iconOnlyBranch {
							ui.Text(c, branch).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(branchMaxW).MinWidth(0)
						}
					})
				}
			}
		})

		rightGap := float32(4)
		if compactDocked {
			rightGap = 2
		}
		rightMeta := ui.Row(c.Key("composer-meta-right-" + blk.ID)).GapX(rightGap).GapY(2).
			AlignItems(ui.Center).Justify(ui.End).MinWidth(0)
		if a.viewport.DockedComposer {
			rightMeta.Shrink(0)
		} else {
			rightMeta.Grow(1).Shrink(1)
			if !sideChatRow {
				rightMeta.Wrap()
			}
		}
		rightMeta.Children(func() {
			// Show the remembered model even before the daemon's model list
			// loads, instead of falling back to "Default Model".
			effEngine := a.effectivePaneEngine(blk, pv)
			metaSID := a.blockWorkspaceServerID(blk)
			if metaSID == localServerID && proj.ID != "" {
				metaSID, _ = splitServerEntityID(proj.ID)
			}
			modelLabel := tx.AgentModelDefault()
			if effModel != "" {
				modelLabel = effModel
				for _, opt := range a.modelSelectOptionsForEngine(tx, metaSID, effEngine) {
					if opt.Value == effModel {
						modelLabel = opt.Label
						break
					}
				}
			} else if effEngine == agentsvc.EngineAntigravity || effEngine == agentsvc.EngineClaude {
				if defMod, ok := a.modelOptionForEngine(metaSID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
					modelLabel = strings.TrimSpace(defMod.DisplayName)
				}
			}
			effortLabel := agentEffortLabel(tx, shownEffort)
			combinedLabel := modelLabel
			if effortLabel != "" {
				combinedLabel = modelLabel + " · " + effortLabel
			}
			curSess := ""
			if blk != nil {
				curSess = blk.SessionID
			}
			curLoc := a.effectiveLocale(c)
			if pv.lastRenderedEffort == "" || pv.lastRenderedEffortSess != curSess || pv.lastRenderedEffortLoc != curLoc {
				pv.lastRenderedEffort = effortLabel
				pv.prevRenderedEffort = ""
				pv.effortChangedAt = time.Time{}
				pv.lastRenderedEffortSess = curSess
				pv.lastRenderedEffortLoc = curLoc
			} else if pv.lastRenderedEffort != effortLabel {
				if !disableMotion {
					pv.prevRenderedEffort = pv.lastRenderedEffort
					pv.effortChangedAt = c.Now()
				} else {
					pv.prevRenderedEffort = ""
					pv.effortChangedAt = time.Time{}
				}
				pv.lastRenderedEffort = effortLabel
			}

			mePadX := float32(7)
			meGap := float32(4)
			meMaxW := float32(260)
			if compactDocked || compactSideChat {
				mePadX = 4
				meGap = 3
			}
			if compactDocked {
				meMaxW = 128
				if a.viewport.KeyboardOpen {
					meMaxW = 112
				}
			}
			activeOrchID, _ := a.activePaneOrchestration(blk, pv, sv)
			orchActive := activeOrchID != ""
			meBtn := ui.ButtonBase(c.Key("composer-model-effort-"+blk.ID)).
				Height(metaCtrlH).Padding(0, mePadX).Radius(6).Gap(meGap).MinWidth(workspaceControlSize(c, 0)).Shrink(1).AlignItems(ui.Center)
			if orchActive {
				combinedLabel = tx.SchedOrcCapsuleLabel()
			}
			meBtn.Label(combinedLabel).AccessSelected(pv.modelPickerOpen || orchActive)
			if sideChatRow {
				meBtn.Tooltip(combinedLabel)
			}
			if meBtn.Pressed() {
				meBtn.Background(p.Pressed)
				if !disableMotion {
					meBtn.Scale(0.98, 0.98)
				}
			} else if pv.modelPickerOpen {
				meBtn.Background(surf.RowSelected)
			} else if meBtn.Hovered() {
				meBtn.Background(surf.RowHover)
			} else if orchActive {
				meBtn.Background(p.Accent.Alpha(0.10)).Border(1, p.Accent.Alpha(0.30))
			}
			meBtn.Children(func() {
				if orchActive {
					agentPlanRunIcon.standardView(c, p.Accent).Shrink(0)
					ui.Text(c, tx.SchedOrcCapsuleLabel()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(meMaxW).Shrink(1).MinWidth(0)
					chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
					return
				}
				if isFast && a.modelSupportsFastForEngine(metaSID, effEngine, effModel) {
					agentBoltIcon.standardView(c, p.Accent).Shrink(0)
				} else {
					engineBrandIcon(effEngine).drawView(c, 13, tones.Secondary, 0, false).Shrink(0)
				}
				ui.Text(c, modelLabel).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(meMaxW).Shrink(1).MinWidth(0)
				if effortLabel != "" && !compactSideChat {
					renderEffort := func() {
						ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						renderHD2DStaggeredText(c, "composer-effort-lbl-"+blk.ID, pv.prevRenderedEffort, effortLabel, pv.effortChangedAt, 12, 400, tones.Secondary, 0, disableMotion)
					}
					if sideChatRow {
						ui.Row(c.Key("composer-effort-group-" + blk.ID)).Gap(meGap).AlignItems(ui.Center).Shrink(0).Children(renderEffort)
					} else {
						renderEffort()
					}
				}
				chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
			})
			meBtn.OnClick(func() {
				a.touchHapticSelection(c)
				pv.modelPickerOpen = !pv.modelPickerOpen
				pv.modelListOpen = orchActive && pv.modelPickerOpen
				pv.modelPickerQuery = ""
				if pv.modelPickerOpen {
					if isPhoneWorkspace(c) {
						a.blurFocusedInputs(c)
					}
					if orchActive {
						pv.modelPickerScope = composerScopeOrchestration
						pv.modelPickerFavOnly = false
					}
					pv.modelPickerOpenedAt = c.Now()
					if a.hasControlBackendFor(metaSID) {
						if cxSt, ok := a.codexStatusForServer(metaSID); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(metaSID, 60*time.Second) {
							a.refreshCodexStatusForServerAsync(metaSID)
						}
						if agySt, ok := a.antigravityStatusForServer(metaSID); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(metaSID, 60*time.Second) {
							a.refreshAntigravityStatusForServerAsync(metaSID)
						}
						if clSt, ok := a.claudeStatusForServer(metaSID); !ok || !clSt.Probed || len(clSt.Models) == 0 {
							a.refreshClaudeStatusForServerAsync(metaSID, false)
						}
						if metaSID != localServerID {
							a.ensureExtCLIMaps()
							if !a.agent.extBinariesServerLoaded[metaSID] {
								a.refreshExternalCLIBinariesForServerAsync(metaSID)
							}
						}
					}
				} else {
					pv.modelPickerOpenedAt = time.Time{}
				}
			})
			if !pv.modelPickerOpen {
				pv.modelPickerOpenedAt = time.Time{}
				if pv.modelListOpen {
					pv.modelListOpen = false
				}
				if pv.modelPickerQuery != "" {
					pv.modelPickerQuery = ""
				}
			}
			a.renderAgentModelEffortPopover(c, t, p, tones, tx, blk, pv, meBtn, effModel, shownEffort)

			sandbox := a.agentSandboxSelect(c.Key("composer-sandbox-"+blk.ID), t, p, tones, tx, &pv.sandboxOverride, effSandbox, compactSideChat, func(string) {
				a.agentRememberComposerSelection(blk, pv)
			})
			if !sideChatRow {
				sandbox.Shrink(1)
			}
			a.renderAgentContextRingControl(c, t, p, tones, tx, blk, pv, sv, disableMotion)
			if a.viewport.KeyboardOpen || (!a.isDesktopPlatform() && pv.composerFocused) {
				kbH := metaCtrlH
				kbW := kbH
				if a.viewport.DockedComposer && a.viewport.IsCompact() {
					kbW = max(float32(36), kbH)
				}
				hideKB := ui.ButtonBase(c.Key("composer-dismiss-kb-"+blk.ID)).
					Size(kbW, kbH).Radius(8).Center().Shrink(0).
					Label(tx.AgentHideKeyboard()).Tooltip(tx.AgentHideKeyboard())
				if hideKB.Pressed() {
					hideKB.Background(p.Pressed)
				} else if hideKB.Hovered() {
					hideKB.Background(surf.RowHover)
				} else if a.viewport.DockedComposer && a.viewport.IsCompact() {
					hideKB.Background(p.SurfaceSubtle)
				}
				hideKB.Children(func() {
					renderAgentDisclosureChevron(c, 12, 1, 90, tones.Secondary)
				})
				hideKB.OnClick(func() {
					a.blurFocusedInputs(c)
				})
			}
		})
	}
	if a.viewport.DockedComposer && a.viewport.IsCompact() {
		metaScrollSt := ui.Local(c.Root(), "composer-meta-scroll-st-"+blk.ID, func() ui.ScrollState { return ui.ScrollState{} })
		ms := ui.ScrollHorizontal(c.Key("composer-meta-scroll-"+blk.ID)).FillWidth().
			TrackScroll(metaScrollSt).ScrollbarAxes(false, false)
		applyHorizontalScrollFadeMask(ms, metaScrollSt)
		ms.Children(func() {
			ui.Row(c.Key("composer-meta-"+blk.ID)).MinWidthPercent(100).Padding(0, 2).Gap(6).
				Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(metaChildren)
		})
		return
	}
	metaRow := ui.Row(c.Key("composer-meta-"+blk.ID)).FillWidth().Padding(0, 2).GapX(6).GapY(2).
		Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0)
	if !a.viewport.DockedComposer && !sideChatRow {
		metaRow.Wrap()
	}
	metaRow.Children(metaChildren)
}

func agentPopoverEntrance(now, openedAt time.Time, disableMotion bool) (float32, float32, float32, bool) {
	if disableMotion || openedAt.IsZero() {
		return 1, 1, 0, false
	}
	raw := now.Sub(openedAt).Seconds() / 0.135
	if raw < 0 {
		raw = 0
	}
	if raw >= 1 {
		return 1, 1, 0, false
	}
	u := float32(1 - math.Pow(1-raw, 3))
	return 0.68 + 0.32*u, 0.97 + 0.03*u, 4 * (1 - u), true
}

type modelEffortPickerState struct {
	open           *bool
	listOpen       *bool
	query          *string
	scope          *string
	favOnly        *bool
	expanded       *bool
	openedAt       *time.Time
	stageChangedAt *time.Time
	effortSlider   *agentEffortSliderState
}

type modelEffortPickerProps struct {
	keyID                    string
	attachFrom               ui.Anchor
	attachTo                 ui.Anchor
	serverID                 string
	engine                   string
	canSwitchEngine          bool
	model                    string
	shownEffort              string
	fastMode                 bool
	hasOverride              bool
	state                    modelEffortPickerState
	extraAgents              []composerAgentSpec
	orchestrations           []composerModelRowItem
	activeOrchestrationID    string
	onConfigureOrchestration func()
	agentModelsFn            func(engine string) []composerModelRowItem
	effortOptionsFn          func(engine, model string) []selectOption
	recEffortFn              func(engine, model string) string
	supportsFastFn           func(engine, model string) bool
	modelDisplayFn           func(engine, model string) string
	onSelectModel            func(engine, model string, closePopover bool)
	onSelectEffort           func(effort string)
	onToggleFast             func(nextFast bool)
	contextWindow            string
	alwaysThinking           *bool
	ultracode                bool
	providerInstanceID       string
	onToggleContextWindow    func(next string)
	onToggleAlwaysThinking   func(next *bool)
	onToggleUltracode        func(next bool)
	onSelectProviderInstance func(instID string)
	onReset                  func()
}

func (a *app) renderAgentModelEffortPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, anchor ui.Element, effModel, shownEffort string,
) {
	effEngine := a.effectivePaneEngine(blk, pv)
	canSwitchEngine := a.canSwitchPaneEngine(blk)
	popSID := a.blockWorkspaceServerID(blk)
	if popSID == localServerID {
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			popSID, _ = splitServerEntityID(proj.ID)
		}
	}
	var sv *agentSessionView
	if blk != nil && blk.SessionID != "" {
		sv = a.agent.sessions[blk.SessionID]
	}
	activeOrchID, _ := a.activePaneOrchestration(blk, pv, sv)
	ctxWin, alwaysThink, ultra, provInstID := a.agentResolvePaneClaudeExtras(blk, pv)

	a.renderModelEffortPopoverCore(c, t, p, tones, tx, anchor, modelEffortPickerProps{
		keyID:                 blk.ID,
		attachFrom:            ui.AnchorTopEnd,
		attachTo:              ui.AnchorBottomEnd,
		serverID:              popSID,
		engine:                effEngine,
		canSwitchEngine:       canSwitchEngine,
		model:                 effModel,
		shownEffort:           shownEffort,
		fastMode:              a.agentPaneFastMode(pv),
		contextWindow:         ctxWin,
		alwaysThinking:        alwaysThink,
		ultracode:             ultra,
		providerInstanceID:    provInstID,
		hasOverride:           pv.engineOverride != "" || pv.modelOverride != "" || pv.effortOverride != "" || pv.contextWindowOverride != "" || pv.alwaysThinkingOverride != nil || pv.ultracodeOverride != nil || pv.providerInstanceOverride != "",
		orchestrations:        a.availableComposerOrchestrations(tx),
		activeOrchestrationID: activeOrchID,
		onConfigureOrchestration: func() {
			a.openDeviceSettingsForHost(popSID, "integrations")
		},
		state: modelEffortPickerState{
			open:           &pv.modelPickerOpen,
			listOpen:       &pv.modelListOpen,
			query:          &pv.modelPickerQuery,
			scope:          &pv.modelPickerScope,
			favOnly:        &pv.modelPickerFavOnly,
			expanded:       &pv.modelPickerExpanded,
			openedAt:       &pv.modelPickerOpenedAt,
			stageChangedAt: &pv.modelPickerStageChangedAt,
			effortSlider:   &pv.effortSlider,
		},
		onSelectModel: func(engine, model string, closePopover bool) {
			a.selectComposerEngineAndModel(tx, blk, pv, popSID, engine, model, closePopover)
		},
		onSelectEffort: func(val string) {
			pv.effortOverride = val
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onToggleFast: func(nextFast bool) {
			a.agentSetPaneFastMode(pv, nextFast)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onToggleContextWindow: func(next string) {
			pv.contextWindowOverride = next
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onToggleAlwaysThinking: func(next *bool) {
			pv.alwaysThinkingOverride = next
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onToggleUltracode: func(next bool) {
			v := next
			pv.ultracodeOverride = &v
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onSelectProviderInstance: func(instID string) {
			pv.providerInstanceOverride = instID
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onReset: func() {
			pv.engineOverride = ""
			pv.modelOverride = ""
			pv.effortOverride = ""
			pv.contextWindowOverride = ""
			pv.alwaysThinkingOverride = nil
			pv.ultracodeOverride = nil
			pv.providerInstanceOverride = ""
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
	})
}

func (a *app) renderModelEffortPopoverCore(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	anchor ui.Element, props modelEffortPickerProps,
) {
	st := props.state
	if st.open == nil || st.listOpen == nil || st.query == nil || st.scope == nil || st.favOnly == nil || st.expanded == nil || st.openedAt == nil || st.stageChangedAt == nil || st.effortSlider == nil {
		return
	}
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)
	keyID := props.keyID
	blkShim := &UIBlock{ID: keyID}
	attachFrom := props.attachFrom
	attachTo := props.attachTo
	if attachFrom == 0 && attachTo == 0 {
		attachFrom = ui.AnchorTopEnd
		attachTo = ui.AnchorBottomEnd
	}
	searchFocused := ui.Local(c.Root(), "model-picker-search-focus-"+keyID, func() bool { return false })
	if !*st.open {
		*searchFocused = false
	}
	phonePopoverOrSheet(c, "model-effort-sheet-"+keyID, anchor, st.open, tx.AgentModelPickerLabel(),
		surf.PopoverBg, surf.PopoverBorder, func() {
			*searchFocused = false
			a.blurFocusedInputs(c)
		}, func(panel ui.Element, sheet bool) {
			if !*st.open {
				*searchFocused = false
			}
			c.OnWindowShortcut(0, ui.KeyEscape, func() {
				*st.open = false
				*st.listOpen = false
				*st.query = ""
				*searchFocused = false
			})

			effEngine := props.engine
			effModel := props.model
			shownEffort := props.shownEffort
			canSwitchEngine := props.canSwitchEngine
			popSID := props.serverID

			agents := a.availableComposerAgents(tx, popSID)
			if isSecondaryOptionalCLIDriver(effEngine) {
				hasEff := false
				for _, ag := range agents {
					if ag.ID == effEngine {
						hasEff = true
						break
					}
				}
				if !hasEff {
					agents = append(agents, composerAgentSpec{
						ID:        effEngine,
						Label:     a.engineDisplayLabel(tx, effEngine),
						Icon:      engineBrandIcon(effEngine),
						Installed: true,
					})
				}
			}
			extraByID := make(map[string]composerAgentSpec, len(props.extraAgents))
			for _, ex := range props.extraAgents {
				dup := false
				for _, ag := range agents {
					if ag.ID == ex.ID {
						dup = true
						break
					}
				}
				if !dup {
					agents = append(agents, ex)
				}
				extraByID[ex.ID] = ex
			}
			activeAgentLabel := a.engineDisplayLabel(tx, effEngine)
			if ex, ok := extraByID[effEngine]; ok && ex.Label != "" {
				activeAgentLabel = ex.Label
			}
			hasOrchestrations := len(props.orchestrations) > 0
			favRows := a.favoriteComposerModelRows(tx, popSID, canSwitchEngine, effEngine)
			if hasOrchestrations {
				for _, orow := range props.orchestrations {
					if a.isFavoriteEngineModel(composerScopeOrchestration, orow.Value) {
						orow.ShowAgent = true
						orow.LockedOther = false
						favRows = append(favRows, orow)
					}
				}
			}
			if props.agentModelsFn != nil && len(props.extraAgents) > 0 {
				for _, ex := range props.extraAgents {
					for _, row := range props.agentModelsFn(ex.ID) {
						if a.isFavoriteEngineModel(row.Engine, row.Value) {
							row.ShowAgent = true
							row.LockedOther = !canSwitchEngine && row.Engine != effEngine
							favRows = append(favRows, row)
						}
					}
				}
			}
			usableFavCount := 0
			for _, fr := range favRows {
				if !fr.LockedOther {
					usableFavCount++
				}
			}

			// Resolve active Stage 2 scope ("favorites", "orchestration", or a valid agent ID).
			scope := strings.TrimSpace(*st.scope)
			if scope == "" {
				switch {
				case props.activeOrchestrationID != "" && hasOrchestrations:
					scope = composerScopeOrchestration
				case *st.favOnly:
					scope = composerScopeFavorites
				default:
					scope = effEngine
				}
			}
			if scope != composerScopeFavorites && !(scope == composerScopeOrchestration && hasOrchestrations) {
				validAgent := false
				for _, ag := range agents {
					if ag.ID == scope && (canSwitchEngine || ag.ID == effEngine) {
						validAgent = true
						break
					}
				}
				if !validAgent {
					if props.activeOrchestrationID != "" && hasOrchestrations {
						scope = composerScopeOrchestration
					} else {
						scope = effEngine
					}
				}
			}
			*st.scope = scope
			*st.favOnly = scope == composerScopeFavorites

			setScope := func(nextScope string, viaPointer bool) {
				if *st.scope == nextScope {
					return
				}
				*st.scope = nextScope
				*st.favOnly = nextScope == composerScopeFavorites
				*st.expanded = false
				if viaPointer && !disableMotion {
					*st.stageChangedAt = c.Now()
				} else {
					*st.stageChangedAt = time.Time{}
				}
			}

			q := strings.ToLower(strings.TrimSpace(*st.query))
			sheetSearchActive := sheet && (ui.FocusedValue(c, searchFocused) || *searchFocused || q != "")
			shownModelName := ""
			if props.modelDisplayFn != nil {
				shownModelName = props.modelDisplayFn(effEngine, effModel)
			}
			if shownModelName == "" {
				activeEngineModels := a.modelSelectOptionsForEngine(tx, popSID, effEngine)
				shownModelName = tx.AgentModelDefault()
				if effModel == "" && effEngine != agentsvc.EngineCodex {
					if defMod, ok := a.modelOptionForEngine(popSID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
						shownModelName = strings.TrimSpace(defMod.DisplayName)
					}
				}
				for _, opt := range activeEngineModels {
					if opt.Value == effModel && (effModel != "" || effEngine == agentsvc.EngineCodex) {
						shownModelName = opt.Label
						break
					}
				}
			}

			var candidateRows []composerModelRowItem
			switch {
			case q != "":
				candidateRows = a.searchComposerModelRows(tx, popSID, q, scope, effEngine, canSwitchEngine)
				if props.agentModelsFn != nil && len(props.extraAgents) > 0 {
					for _, ex := range props.extraAgents {
						for _, row := range props.agentModelsFn(ex.ID) {
							if strings.Contains(strings.ToLower(row.Label), q) ||
								strings.Contains(strings.ToLower(row.Value), q) ||
								strings.Contains(strings.ToLower(row.AgentLabel), q) {
								row.ShowAgent = true
								row.LockedOther = !canSwitchEngine && row.Engine != effEngine
								candidateRows = append(candidateRows, row)
							}
						}
					}
				}
				if hasOrchestrations {
					orchMatchAll := strings.Contains("orchestration", q) || strings.Contains("编排", q)
					for _, orow := range props.orchestrations {
						if orchMatchAll ||
							strings.Contains(strings.ToLower(orow.Label), q) ||
							strings.Contains(strings.ToLower(orow.Value), q) ||
							strings.Contains(strings.ToLower(orow.Subtitle), q) ||
							strings.Contains(strings.ToLower(orow.AgentLabel), q) {
							orow.ShowAgent = true
							orow.LockedOther = false
							candidateRows = append(candidateRows, orow)
						}
					}
				}
			case scope == composerScopeFavorites:
				candidateRows = favRows
			case scope == composerScopeOrchestration && hasOrchestrations:
				candidateRows = props.orchestrations
			default:
				if props.agentModelsFn != nil {
					if _, isExtra := extraByID[scope]; isExtra {
						candidateRows = props.agentModelsFn(scope)
					}
				}
				if candidateRows == nil {
					candidateRows = a.agentComposerModelRows(tx, popSID, scope)
				}
			}

			canCollapse := !sheet && *st.listOpen && q == "" && scope != composerScopeFavorites && scope != composerScopeOrchestration && len(candidateRows) > 4
			visibleRows := candidateRows
			if canCollapse && !*st.expanded {
				visibleRows = candidateRows[:4]
			}

			// Power-user keyboard shortcuts across BOTH Stage 1 and Stage 2:
			// Cmd+1..9 immediately selects (Agent + Model / Orchestration) and closes the popover.
			// On Stage 1 (!*st.listOpen): uses cross-agent Favorites when starred, otherwise active Orchestration or active agent's top models.
			{
				shortcutRows := visibleRows
				maxHotkeys := 4
				if !*st.listOpen && !sheet {
					if usableFavCount > 0 {
						shortcutRows = favRows
						maxHotkeys = 9
					} else if props.activeOrchestrationID != "" && hasOrchestrations {
						shortcutRows = props.orchestrations
					} else {
						if props.agentModelsFn != nil {
							if _, isExtra := extraByID[effEngine]; isExtra {
								shortcutRows = props.agentModelsFn(effEngine)
							} else {
								shortcutRows = a.agentComposerModelRows(tx, popSID, effEngine)
							}
						} else {
							shortcutRows = a.agentComposerModelRows(tx, popSID, effEngine)
						}
						if len(shortcutRows) > 4 {
							shortcutRows = shortcutRows[:4]
						}
					}
				} else if scope == composerScopeFavorites || q != "" {
					maxHotkeys = 9
				}
				hotkeyIdx := 0
				for _, row := range shortcutRows {
					if row.LockedOther {
						continue
					}
					if hotkeyIdx >= maxHotkeys {
						break
					}
					rEng := row.Engine
					rVal := row.Value
					c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(hotkeyIdx), func() {
						if props.onSelectModel != nil {
							props.onSelectModel(rEng, rVal, true)
						}
					})
					hotkeyIdx++
				}
			}

			if *st.listOpen || sheet {
				scopeOrder := []string{composerScopeFavorites}
				if hasOrchestrations {
					scopeOrder = append(scopeOrder, composerScopeOrchestration)
				}
				for _, ag := range agents {
					if canSwitchEngine || ag.ID == effEngine {
						scopeOrder = append(scopeOrder, ag.ID)
					}
				}
				if len(scopeOrder) > 1 {
					cycleScope := func(delta int) {
						curIdx := 0
						for idx, sid := range scopeOrder {
							if sid == scope {
								curIdx = idx
								break
							}
						}
						nextIdx := (curIdx + delta + len(scopeOrder)) % len(scopeOrder)
						setScope(scopeOrder[nextIdx], false)
					}
					c.OnWindowShortcut(ui.Cmd, ui.KeyBracketLeft, func() { cycleScope(-1) })
					c.OnWindowShortcut(ui.Cmd, ui.KeyBracketRight, func() { cycleScope(1) })
				}
			}

			renderEffortSection := func(allowDrill bool) {
				var effortOpts []selectOption
				if props.effortOptionsFn != nil {
					effortOpts = props.effortOptionsFn(effEngine, effModel)
				} else {
					effortOpts = a.effortSelectOptionsForEngine(tx, popSID, effEngine, effModel)
				}
				maxIdx := max(0, len(effortOpts)-1)
				activeIdx := 0
				for i, opt := range effortOpts {
					if opt.Value == shownEffort {
						activeIdx = i
						break
					}
				}
				recEffort := ""
				if props.recEffortFn != nil {
					recEffort = props.recEffortFn(effEngine, effModel)
				} else {
					recEffort = a.defaultEffortForEngineModel(popSID, effEngine, effModel)
				}
				recIdx := 0
				for i, opt := range effortOpts {
					if opt.Value == recEffort {
						recIdx = i
						break
					}
				}
				modelKey := effEngine + "|" + effModel + "|" + strconv.Itoa(len(effortOpts))
				now := c.Now()
				if len(effortOpts) > 0 {
					st.effortSlider.sync(modelKey, activeIdx, maxIdx, effortOpts, now, disableMotion)
				}

				dx, dy := st.effortSlider.shakeAt(now, disableMotion)
				if dx != 0 || dy != 0 {
					c.AnimationFrame()
				}
				if !sheet && allowDrill {
					panel.Column().Width(effortCardWidth).MaxWidthPercent(94).
						Margin(4, 0, 4, 0).Padding(12, effortCardPadX, 14, effortCardPadX).Gap(10).Radius(16).
						Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
						Shadow(0, 8, 26, 0, ui.RGBA(0, 0, 0, 0.24)).AttachEdgeMargin(10).
						AttachTo(anchor, attachFrom, attachTo).
						Label(tx.AgentModelPickerLabel())
					if dx != 0 || dy != 0 {
						panel.Translate(dx, dy)
					}
				}

				btnSize := float32(26)
				if sheet {
					btnSize = 34
				}
				canFast := false
				if props.supportsFastFn != nil {
					canFast = props.supportsFastFn(effEngine, effModel)
				} else {
					canFast = a.modelSupportsFastForEngine(popSID, effEngine, effModel)
				}
				fastCooldown := false
				if effEngine == agentsvc.EngineClaude {
					if clSt, ok := a.claudeStatusForServer(popSID); ok && strings.EqualFold(strings.TrimSpace(clSt.FastModeState), "cooldown") {
						fastCooldown = true
					}
				}
				isFast := canFast && !fastCooldown && props.fastMode
				renderFastControl := func() {
					if effEngine != agentsvc.EngineCodex && effEngine != agentsvc.EngineClaude {
						if !sheet {
							// Invisible balance spacer matching resetBtn width so the Effort title & Agent·Model pill stay centered without duplicating the Agent icon.
							ui.Box(c).Size(btnSize, btnSize).Shrink(0)
						}
					} else if !canFast || fastCooldown {
						tip := tx.AgentFastModeUnsupported()
						if fastCooldown {
							tip = tx.AgentFastModeCooldown()
						}
						ui.ButtonBase(c.Key("fast-mode-btn-"+keyID)).
							Size(btnSize, btnSize).Radius(7).Center().Shrink(0).Opacity(0.38).Disabled(true).
							Label(tx.AgentFastMode()).Tooltip(tip).AccessSelected(false).
							Children(func() {
								agentBoltOutlineIcon.standardView(c, tones.Tertiary)
							})
					} else {
						fastBtn := ui.ButtonBase(c.Key("fast-mode-btn-"+keyID)).
							Size(btnSize, btnSize).Radius(7).Center().Shrink(0).
							Label(tx.AgentFastMode()).Tooltip(tx.AgentFastMode()).AccessSelected(isFast)
						fastCol := tones.Tertiary
						boltIcon := agentBoltOutlineIcon
						if fastBtn.Pressed() {
							fastBtn.Background(p.Pressed)
						} else if isFast {
							fastBtn.Background(p.AccentContainer)
							fastCol = p.Accent
							boltIcon = agentBoltIcon
						} else if touchHover(c, fastBtn) {
							fastBtn.Background(surf.RowHover)
							fastCol = tones.Secondary
						}
						fastBtn.Children(func() {
							boltIcon.standardView(c, fastCol)
						})
						fastBtn.OnClick(func() {
							a.touchHapticSelection(c)
							if props.onToggleFast != nil {
								props.onToggleFast(!isFast)
							}
						})
					}
				}
				renderResetControl := func() {
					hasOverride := props.hasOverride
					resetBtn := ui.ButtonBase(c.Key("model-reset-btn-"+keyID)).
						Size(btnSize, btnSize).Radius(7).Center().Shrink(0).
						Label(tx.AgentResetModelEffort()).Tooltip(tx.AgentResetModelEffort()).
						Disabled(!hasOverride)
					resetCol := tones.Tertiary
					if !hasOverride {
						resetBtn.Opacity(0.32)
					} else if resetBtn.Pressed() {
						resetBtn.Background(p.Pressed)
						resetCol = p.Text
					} else if touchHover(c, resetBtn) {
						resetBtn.Background(surf.RowHover)
						resetCol = tones.Secondary
					}
					resetBtn.Children(func() {
						agentResetIcon.standardView(c, resetCol)
					})
					resetBtn.OnClick(func() {
						a.touchHapticSelection(c)
						if props.onReset != nil {
							props.onReset()
						}
					})
				}
				renderEffortBody := func() {
					ui.Row(c.Key("effort-header-" + keyID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						if sheet {
							ui.Row(c.Key("effort-header-left-" + keyID)).MinWidth(56).Gap(2).AlignItems(ui.Center).Justify(ui.Start).Shrink(0).Children(func() {
								renderFastControl()
								renderResetControl()
							})
						} else {
							renderFastControl()
						}

						ui.Column(c.Key("effort-title-col-" + keyID)).Grow(1).MinWidth(0).
							AlignItems(ui.Center).Gap(2).Children(func() {
							activeLabel := agentEffortLabel(tx, shownEffort)
							if activeIdx >= 0 && activeIdx < len(effortOpts) {
								activeLabel = effortOpts[activeIdx].Label
							}
							if activeLabel == "" {
								activeLabel = shownModelName
							}
							a.renderEffortAnimatedTitle(c, t, p, st.effortSlider, activeLabel, now, disableMotion)

							if allowDrill {
								modelDrillBtn := ui.ButtonBase(c.Key("model-drill-"+keyID)).
									Height(22).Padding(0, 7).Radius(6).Gap(4).
									AlignItems(ui.Center).Justify(ui.Center).MinWidth(0).MaxWidthPercent(100).
									Label(shownModelName)
								if modelDrillBtn.Pressed() {
									modelDrillBtn.Background(p.Pressed)
									if !disableMotion {
										modelDrillBtn.Scale(0.98, 0.98)
									}
								} else if modelDrillBtn.Hovered() {
									modelDrillBtn.Background(surf.RowHover)
								}
								modelDrillBtn.Children(func() {
									engineBrandIcon(effEngine).drawView(c, 11.5, tones.Secondary, 0, false).Shrink(0)
									ui.Text(c, shownModelName).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
									agentChevronRight.standardView(c, tones.Tertiary).Shrink(0)
								})
								modelDrillBtn.OnClick(func() {
									*st.listOpen = true
									*st.query = ""
									if usableFavCount > 0 {
										*st.scope = composerScopeFavorites
										*st.favOnly = true
									} else {
										*st.scope = effEngine
										*st.favOnly = false
									}
									if !disableMotion {
										*st.stageChangedAt = c.Now()
									}
								})
							} else {
								ui.Row(c).Gap(4).AlignItems(ui.Center).MaxWidthPercent(100).Children(func() {
									engineBrandIcon(effEngine).drawView(c, 11.5, tones.Secondary, 0, false).Shrink(0)
									ui.Text(c, shownModelName).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
								})
							}
						})

						if sheet {
							doneBtn := ui.ButtonBase(c.Key("model-sheet-done-"+keyID)).
								Height(32).Padding(0, 12).Radius(16).Center().Shrink(0).
								Background(p.AccentContainer).Label(tx.AgentImageEditorDone())
							if doneBtn.Pressed() {
								doneBtn.Background(p.Pressed)
							}
							applyTouchPressScale(c, doneBtn, 0.95, disableMotion)
							doneBtn.Children(func() {
								ui.Text(c, tx.AgentImageEditorDone()).FontSize(13).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
							})
							doneBtn.OnClick(func() {
								a.touchHapticLight(c)
								*searchFocused = false
								*st.open = false
								*st.listOpen = false
								*st.query = ""
							})
						} else {
							renderResetControl()
						}
					})

					if len(effortOpts) > 1 {
						renderSlider := func() {
							a.renderAgentPixelEffortSlider(c, t, p, tones, surf, tx, blkShim, st.effortSlider, effortOpts, recIdx, maxIdx, disableMotion, func(val string) {
								if props.onSelectEffort != nil {
									props.onSelectEffort(val)
								}
							})
						}
						if sheet {
							ui.Column(c.Key("effort-slider-tight-" + keyID)).FillWidth().Gap(0).Children(renderSlider)
						} else {
							renderSlider()
						}
					} else {
						ui.Row(c).FillWidth().Justify(ui.Center).Padding(2, 4, 0, 4).Children(func() {
							ui.Text(c, tx.ComposerPickerEffortAuto()).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
						})
					}
				}
				if sheet {
					ui.Column(c.Key("effort-sheet-section-" + keyID)).FillWidth().Gap(4).Children(renderEffortBody)
				} else {
					renderEffortBody()
				}

				if effEngine == agentsvc.EngineClaude {
					modOpt, hasMod := a.modelOptionForEngine(popSID, effEngine, effModel)
					supports1M := hasMod && slices.Contains(modOpt.ContextWindows, "1m")
					supportsThinkToggle := hasMod && modOpt.SupportsThinkingToggle
					supportsUltra := hasMod && modOpt.SupportsUltracodeMode()
					clSt, _ := a.claudeStatusForServer(popSID)
					hasMultiInst := len(clSt.Config.Instances) > 1 && props.onSelectProviderInstance != nil
					if supports1M || supportsThinkToggle || supportsUltra || hasMultiInst {
						renderClaudePill := func(pillKey, label string, active bool, onClick func()) {
							btn := ui.ButtonBase(c.Key(pillKey)).Height(22).Padding(0, 8).Radius(6).Center().
								Label(label).AccessSelected(active)
							fg := tones.Secondary
							if active {
								btn.Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.35))
								fg = p.AccentOnContainer
							} else if btn.Pressed() {
								btn.Background(p.Pressed)
							} else if btn.Hovered() {
								btn.Background(surf.RowHover)
							} else {
								btn.Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
							}
							btn.Children(func() {
								ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
							})
							btn.OnClick(onClick)
						}
						ui.Row(c.Key("claude-extra-toggles-"+keyID)).FillWidth().Wrap().Gap(5).Justify(ui.Center).Padding(2, 0, 0, 0).Children(func() {
							if supports1M && props.onToggleContextWindow != nil {
								is1M := strings.EqualFold(strings.TrimSpace(props.contextWindow), "1m")
								renderClaudePill("claude-1m-"+keyID, tx.ClaudeOption1MContext(), is1M, func() {
									if is1M {
										props.onToggleContextWindow("200k")
									} else {
										props.onToggleContextWindow("1m")
									}
								})
							}
							if supportsThinkToggle && props.onToggleAlwaysThinking != nil {
								thinkOn := props.alwaysThinking == nil || *props.alwaysThinking
								renderClaudePill("claude-think-"+keyID, tx.ClaudeOptionThinking(), thinkOn, func() {
									next := !thinkOn
									props.onToggleAlwaysThinking(&next)
								})
							}
							if supportsUltra && props.onToggleUltracode != nil {
								renderClaudePill("claude-ultra-"+keyID, tx.ClaudeOptionUltracode(), props.ultracode, func() {
									props.onToggleUltracode(!props.ultracode)
								})
							}
							if hasMultiInst {
								curInst := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(props.providerInstanceID)), "claude:")
								if curInst == "" {
									curInst = strings.ToLower(strings.TrimSpace(clSt.Config.ActiveInstanceID))
								}
								for _, inst := range clSt.Config.Instances {
									item := inst
									lbl := strings.TrimSpace(item.Name)
									if lbl == "" {
										lbl = item.ID
									}
									isCur := strings.EqualFold(curInst, item.ID)
									renderClaudePill("claude-inst-"+keyID+"-"+item.ID, lbl, isCur, func() {
										props.onSelectProviderInstance("claude:" + item.ID)
									})
								}
							}
						})
					}
				}
			}

			renderSearchBar := func() {
				placeholder := tx.ComposerPickerSearchAllPlaceholder()
				if !canSwitchEngine {
					placeholder = tx.AgentModelSearchPlaceholder()
				} else if hasOrchestrations {
					placeholder = tx.ComposerPickerSearchWithOrchPlaceholder()
				}
				if sheet {
					ui.Row(c.Key("model-picker-search-wrap-"+keyID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						searchRow := ui.Row(c.Key("model-picker-search-box-"+keyID)).Grow(1).MinWidth(0).Height(38).
							Padding(0, 10).Radius(10).Gap(6).AlignItems(ui.Center).
							Background(surf.SegmentTrackBg).Border(1, surf.PopoverBorder.Alpha(0.65))
						searchRow.Children(func() {
							agentSearchIcon.standardView(c, tones.Tertiary).Shrink(0)
							in := ui.TextInputBase(c.Key("model-picker-search-"+keyID), st.query).
								FocusBind(searchFocused, true).
								Grow(1).MinWidth(0).Height(34).
								FontSize(14).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
								Placeholder(placeholder).Label(tx.AgentModelSearchPlaceholder())
							if in.Focused() {
								searchRow.Border(1, p.Accent.Alpha(0.75))
							}
							in.OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape {
									*searchFocused = false
									if *st.query != "" {
										*st.query = ""
										return true
									}
									*st.open = false
									*st.listOpen = false
									return true
								}
								return false
							})
							if *st.query != "" {
								clr := ui.ButtonBase(c.Key("model-picker-search-clear-"+keyID)).
									Size(28, 28).Radius(14).Center().Shrink(0).
									Label(tx.SidebarSearchClear())
								if clr.Pressed() {
									clr.Background(p.Pressed)
								}
								clr.Children(func() {
									closeIcon.drawView(c, 12, tones.Tertiary, 0, false)
								})
								clr.OnClick(func() {
									a.touchHapticLight(c)
									*st.query = ""
								})
							}
						})
						if sheetSearchActive {
							cancelBtn := ui.ButtonBase(c.Key("model-picker-search-cancel-"+keyID)).
								Height(38).Padding(0, 6).Radius(8).Center().Shrink(0).
								Label(tx.AgentRenameCancel())
							if cancelBtn.Pressed() {
								cancelBtn.Background(p.Pressed)
							}
							applyTouchPressScale(c, cancelBtn, 0.96, disableMotion)
							cancelBtn.Children(func() {
								ui.Text(c, tx.AgentRenameCancel()).FontSize(14).FontWeight(500).TextColor(p.Accent).SingleLine()
							})
							cancelBtn.OnClick(func() {
								a.touchHapticLight(c)
								*st.query = ""
								*searchFocused = false
							})
						}
					})
					return
				}

				searchH := float32(28)
				searchRow := ui.Row(c.Key("model-picker-search-box-"+keyID)).FillWidth().Height(searchH).
					Padding(0, 6).Gap(6).AlignItems(ui.Center).
					BorderWidth(0, 0, 1, 0).BorderColor(surf.PopoverBorder)
				searchRow.Children(func() {
					agentSearchIcon.standardView(c, tones.Tertiary).Shrink(0)
					in := ui.TextInputBase(c.Key("model-picker-search-"+keyID), st.query).
						Grow(1).MinWidth(0).Height(searchH - 4).
						FontSize(12.5).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
						Placeholder(placeholder).Label(tx.AgentModelSearchPlaceholder())
					if autoFocus := ui.Local(in, "model-search-autofocus", func() bool { return false }); !*autoFocus {
						*autoFocus = true
						in.Focus()
					}
					if in.Focused() {
						searchRow.BorderColor(p.Accent)
					}
					in.OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape {
							*st.open = false
							*st.listOpen = false
							*st.query = ""
							return true
						}
						return false
					})
				})
			}

			renderRows := func() {
				scopeLoading := q == "" && scope != composerScopeFavorites && scope != composerScopeOrchestration && a.modelCatalogLoadingForEngine(popSID, scope)
				if len(visibleRows) == 0 {
					if scopeLoading {
						ui.Row(c.Key("model-loading-"+keyID)).FillWidth().Padding(14, 10).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.ExplorerLoading()).FontSize(12).TextColor(tones.Tertiary)
						})
						return
					}
					if scope == composerScopeFavorites && q == "" {
						ui.Column(c.Key("model-fav-empty-"+keyID)).FillWidth().Padding(14, 10).Gap(8).
							AlignItems(ui.Start).Children(func() {
							ui.Text(c, tx.AgentModelFavoritesEmpty()).FontSize(12.5).FontWeight(500).TextColor(tones.Secondary)
							ui.Text(c, tx.ComposerPickerFavSubtitle()).FontSize(11.5).TextColor(tones.Tertiary)
							browseLbl := tx.ComposerPickerBrowseCurrentFmt(activeAgentLabel)
							browseBtn := ui.ButtonBase(c.Key("model-fav-browse-agent-"+keyID)).
								Height(a.touchControlSize(c, 26)).Padding(0, 12).Radius(8).Gap(5).
								AlignItems(ui.Center).Justify(ui.Center).
								Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
								Label(browseLbl)
							if browseBtn.Pressed() {
								browseBtn.Background(p.Pressed)
							} else if touchHover(c, browseBtn) {
								browseBtn.Background(surf.RowHover)
							}
							applyTouchPressScale(c, browseBtn, 0.96, disableMotion)
							browseBtn.Children(func() {
								engineBrandIcon(effEngine).drawView(c, 12, p.Accent, 0, false).Shrink(0)
								ui.Text(c, browseLbl).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
								agentChevronRight.standardView(c, tones.Tertiary).Shrink(0)
							})
							browseBtn.OnClick(func() {
								a.touchHapticSelection(c)
								setScope(effEngine, true)
							})
						})
						return
					}
					if scope == agentsvc.EngineClaude && q == "" {
						clSt, _ := a.claudeStatusForServer(popSID)
						ui.Column(c.Key("model-claude-empty-"+keyID)).FillWidth().Padding(14, 10).Gap(8).
							AlignItems(ui.Start).Children(func() {
							msg := tx.ClaudeStatusAuthRequired()
							if !clSt.Installed {
								msg = tx.ClaudeStatusMissingBinary()
							}
							ui.Text(c, msg).FontSize(12).TextColor(tones.Secondary)
							emptyBtnH := a.touchControlSize(c, 26)
							ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
								if !clSt.Installed && popSID == localServerID {
									instBtn := ui.ButtonBase(c.Key("model-claude-install-"+keyID)).
										Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
										Background(p.Accent).Label(tx.ClaudeBannerInstallAction())
									applyTouchPressScale(c, instBtn, 0.96, disableMotion)
									instBtn.Children(func() {
										ui.Text(c, tx.ClaudeBannerInstallAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
									})
									instBtn.OnClick(func() {
										a.touchHapticSelection(c)
										a.installExternalCLIBinaryAsync(agentsvc.EngineClaude)
									})
								} else if clSt.Installed && clSt.AuthStatus == agentsvc.ClaudeAuthStatusUnauthenticated {
									signBtn := ui.ButtonBase(c.Key("model-claude-signin-"+keyID)).
										Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
										Background(p.Accent).Label(tx.ClaudeBannerSignInAction())
									applyTouchPressScale(c, signBtn, 0.96, disableMotion)
									signBtn.Children(func() {
										ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
									})
									signBtn.OnClick(func() {
										a.touchHapticSelection(c)
										a.runClaudeRPCForServer(popSID, "claude.auth.login", nil, 20*time.Second)
									})
								}
								setBtn := ui.ButtonBase(c.Key("model-claude-settings-"+keyID)).
									Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
									Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
									Label(tx.AgyBannerSettingsAction())
								applyTouchPressScale(c, setBtn, 0.96, disableMotion)
								setBtn.Children(func() {
									ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
								})
								setBtn.OnClick(func() {
									a.touchHapticSelection(c)
									*st.open = false
									*st.listOpen = false
									a.openDeviceSettingsForHost(popSID, "integrations")
								})
							})
						})
						return
					}
					if scope == agentsvc.EngineAntigravity && q == "" {
						agySt, _ := a.antigravityStatusForServer(popSID)
						ui.Column(c.Key("model-agy-empty-"+keyID)).FillWidth().Padding(14, 10).Gap(8).
							AlignItems(ui.Start).Children(func() {
							msg := tx.AgyStatusAuthRequired()
							if !agySt.Installed {
								msg = tx.AgyStatusMissingBinary()
							}
							ui.Text(c, msg).FontSize(12).TextColor(tones.Secondary)
							emptyBtnH := a.touchControlSize(c, 26)
							ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
								if agySt.Installed && !agySt.Account.SignedIn {
									signBtn := ui.ButtonBase(c.Key("model-agy-signin-"+keyID)).
										Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
										Background(p.Accent).Label(tx.AgyBannerSignInAction())
									applyTouchPressScale(c, signBtn, 0.96, disableMotion)
									signBtn.Children(func() {
										ui.Text(c, tx.AgyBannerSignInAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
									})
									signBtn.OnClick(func() {
										a.touchHapticSelection(c)
										a.runAntigravityAuthRPCForServer(popSID, "antigravity.auth.login", nil, 20*time.Second)
									})
								}
								setBtn := ui.ButtonBase(c.Key("model-agy-settings-"+keyID)).
									Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
									Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
									Label(tx.AgyBannerSettingsAction())
								applyTouchPressScale(c, setBtn, 0.96, disableMotion)
								setBtn.Children(func() {
									ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
								})
								setBtn.OnClick(func() {
									a.touchHapticSelection(c)
									*st.open = false
									*st.listOpen = false
									a.openDeviceSettingsForHost(popSID, "integrations")
								})
							})
						})
						return
					}
					ui.Row(c).Padding(12, 8).Children(func() {
						ui.Text(c, tx.AgentModelNoMatches()).FontSize(12).TextColor(tones.Tertiary)
					})
					return
				}

				rowH := float32(30)
				starSize := float32(26)
				maxHotkeys := 4
				if scope == composerScopeFavorites || q != "" {
					maxHotkeys = 9
				}
				rowPadEnd := float32(12)
				itemRadius := float32(6)
				itemPadX := float32(8)
				itemGap := float32(6)
				labelFontSize := float32(12.5)
				subFontSize := float32(11)
				if sheet {
					rowH = 46
					starSize = 44
					rowPadEnd = 8
					itemRadius = 10
					itemPadX = 10
					itemGap = 8
					labelFontSize = 14
					subFontSize = 12
				}
				hotkeyIdx := 0
				for _, row := range visibleRows {
					isActive := false
					if row.IsOrchestration {
						isActive = row.Value == props.activeOrchestrationID
					} else {
						isActive = props.activeOrchestrationID == "" && row.Engine == effEngine && row.Value == effModel
					}
					isFav := a.isFavoriteEngineModel(row.Engine, row.Value)
					slugSuffix := row.Value
					if slugSuffix == "" {
						slugSuffix = "default"
					}
					keySuffix := row.Engine + "-" + slugSuffix
					rEng := row.Engine
					rVal := row.Value
					lockedRow := row.LockedOther
					showShortcut := ""
					if !sheet && !lockedRow && hotkeyIdx < maxHotkeys {
						showShortcut = platformCmdKeyText("⌘", "Ctrl+") + strconv.Itoa(hotkeyIdx+1)
						hotkeyIdx++
					}
					curRowH := rowH
					if row.Subtitle != "" {
						curRowH = 44
						if sheet {
							curRowH = 56
						}
					}

					ui.Row(c.Key("model-row-" + keyID + "-" + keySuffix)).FillWidth().MinHeight(curRowH).PaddingEnd(rowPadEnd).Gap(2).AlignItems(ui.Center).Children(func() {
						item := ui.ButtonBase(c.Key("model-opt-"+keyID+"-"+keySuffix)).
							MinHeight(curRowH).Grow(1).MinWidth(0).Radius(itemRadius).Padding(0, itemPadX).Gap(itemGap).
							AlignItems(ui.Center).Justify(ui.Start).
							Role(ui.RoleOption).Label(row.Label).AccessSelected(isActive).
							Disabled(lockedRow)
						if lockedRow {
							item.Opacity(0.42).Tooltip(tx.ComposerPickerAgentLockedFmt(activeAgentLabel))
						} else {
							if item.Pressed() {
								item.Background(p.Pressed)
								if !disableMotion {
									item.Scale(0.99, 0.99)
								}
							} else if isActive {
								item.Background(surf.RowSelected)
								if sheet {
									item.Border(0.5, p.Accent.Alpha(0.28))
								}
							} else if touchHover(c, item) {
								item.Background(surf.RowSelected)
							}
						}
						item.Children(func() {
							iconCol := tones.Secondary
							if isActive {
								iconCol = p.Accent
							}
							if row.IsOrchestration {
								row.AgentIcon.standardView(c, iconCol).Shrink(0)
							} else if row.ShowAgent {
								row.AgentIcon.drawView(c, 13, iconCol, 0, false).Shrink(0)
							} else if row.Value == "" {
								agentSparkIcon.standardView(c, p.Accent).Shrink(0)
							} else {
								row.AgentIcon.drawView(c, 12.5, iconCol, 0, false).Shrink(0)
							}

							if row.Subtitle != "" {
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
										lbl := ui.Text(c, row.Label).FontSize(labelFontSize).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
										if isActive {
											lbl.FontWeight(600)
											agentCheckIcon.standardView(c, p.Accent).Shrink(0)
										}
									})
									ui.Text(c, row.Subtitle).FontSize(subFontSize).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
								})
							} else {
								lbl := ui.Text(c, row.Label).FontSize(labelFontSize).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
								if isActive {
									lbl.FontWeight(600)
									agentCheckIcon.standardView(c, p.Accent).Shrink(0)
								}
								ui.Box(c).Grow(1).MinWidth(4)
							}
							if row.ShowAgent {
								ui.Text(c, row.AgentLabel).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
							}
							if agentSliceHasModality(row.Modalities, "image") {
								ui.Box(c.Key("model-mod-vis-" + keyID + "-" + keySuffix)).Shrink(0).
									Label(tx.AgentModalityVision()).Tooltip(tx.AgentModalityVision()).Children(func() {
									agentVisionIcon.standardView(c, tones.Tertiary)
								})
							}
							if agentSliceHasModality(row.Modalities, "audio") {
								ui.Box(c.Key("model-mod-aud-" + keyID + "-" + keySuffix)).Shrink(0).
									Label(tx.AgentModalityAudio()).Tooltip(tx.AgentModalityAudio()).Children(func() {
									agentAudioWaveIcon.standardView(c, tones.Tertiary)
								})
							}
							if showShortcut != "" {
								ui.Text(c, showShortcut).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
							}
						})
						item.OnClick(func() {
							a.touchHapticSelection(c)
							*searchFocused = false
							if props.onSelectModel != nil {
								props.onSelectModel(rEng, rVal, sheet)
							}
						})

						if row.IsOrchestration && props.onConfigureOrchestration != nil {
							cfgBtn := ui.ButtonBase(c.Key("model-orch-cfg-"+keyID+"-"+keySuffix)).
								Size(starSize, starSize).Radius(8).Center().Shrink(0).
								Label(tx.SchedOrcConfigureRolesAction()).Tooltip(tx.SchedOrcConfigureRolesAction())
							if cfgBtn.Pressed() {
								cfgBtn.Background(p.Pressed)
							} else if touchHover(c, cfgBtn) {
								cfgBtn.Background(surf.RowHover)
							}
							applyTouchPressScale(c, cfgBtn, 0.90, disableMotion)
							cfgBtn.Children(func() {
								settingsIcon.standardView(c, tones.Tertiary)
							}).OnClick(func() {
								a.touchHapticSelection(c)
								*st.open = false
								*st.listOpen = false
								*st.query = ""
								props.onConfigureOrchestration()
							})
						}

						starLbl := tx.AgentModelFavoriteAdd()
						starIcon := agentStarOutlineIcon
						starCol := tones.Tertiary
						if isFav {
							starLbl = tx.AgentModelFavoriteRemove()
							starIcon = agentStarFilledIcon
							starCol = p.Accent
						}
						starBtn := ui.ButtonBase(c.Key("model-star-"+keyID+"-"+keySuffix)).
							Size(starSize, starSize).Radius(8).Center().Shrink(0).
							Label(starLbl).Tooltip(starLbl).AccessSelected(isFav)
						if starBtn.Pressed() {
							starBtn.Background(p.Pressed)
						} else if touchHover(c, starBtn) {
							starBtn.Background(surf.RowHover)
						}
						applyTouchPressScale(c, starBtn, 0.88, disableMotion)
						starBtn.Children(func() {
							starIcon.standardView(c, starCol)
						})
						starBtn.OnClick(func() {
							a.touchHapticLight(c)
							a.toggleFavoriteEngineModel(rEng, rVal)
						})
					})
				}

				if scopeLoading && len(visibleRows) == 1 && visibleRows[0].Value == "" {
					ui.Row(c.Key("model-loading-footer-"+keyID+"-"+scope)).FillWidth().Padding(6, 10).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.ExplorerLoading()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
					})
				}

				if canCollapse {
					moreLbl := tx.AgentModelShowMore() + " ›"
					if *st.expanded {
						moreLbl = "‹ " + tx.AgentModelShowLess()
					}
					moreBtn := ui.ButtonBase(c.Key("model-show-more-"+keyID)).
						FillWidth().MinHeight(a.touchControlSize(c, 26)).Radius(8).Padding(0, 8).
						AlignItems(ui.Center).Justify(ui.Center).Label(moreLbl)
					if moreBtn.Pressed() {
						moreBtn.Background(p.Pressed)
					} else if touchHover(c, moreBtn) {
						moreBtn.Background(surf.RowHover)
					}
					applyTouchPressScale(c, moreBtn, 0.97, disableMotion)
					moreBtn.Children(func() {
						ui.Text(c, moreLbl).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
					})
					moreBtn.OnClick(func() {
						a.touchHapticSelection(c)
						*st.expanded = !*st.expanded
					})
				}

				if q == "" && isSecondaryOptionalCLIDriver(scope) {
					a.ensureExtCLIMaps()
					loadingKey := a.externalEngineModelsKey(popSID, scope)
					isLoading := a.agent.extModelsLoading[loadingKey]
					refreshLbl := tx.ExtCliRefreshModelsAction()
					refreshBtn := ui.ButtonBase(c.Key("model-ext-refresh-"+keyID+"-"+scope)).
						FillWidth().MinHeight(a.touchControlSize(c, 26)).Radius(8).Padding(0, 8).
						AlignItems(ui.Center).Justify(ui.Center).Label(refreshLbl).Disabled(isLoading)
					if isLoading {
						refreshBtn.Opacity(0.5)
					} else if refreshBtn.Pressed() {
						refreshBtn.Background(p.Pressed)
					} else if touchHover(c, refreshBtn) {
						refreshBtn.Background(surf.RowHover)
					}
					applyTouchPressScale(c, refreshBtn, 0.97, disableMotion)
					refreshBtn.Children(func() {
						ui.Text(c, refreshLbl).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
					})
					refreshBtn.OnClick(func() {
						a.touchHapticSelection(c)
						a.refreshExternalEngineModelsAsync(popSID, scope, true)
					})
				}
			}

			if sheet {
				renderSheetScopePills := func() {
					scopeScrollSt := ui.Local(c.Root(), "model-sheet-scope-st-"+keyID, func() ui.ScrollState { return ui.ScrollState{} })
					sc := ui.ScrollHorizontal(c.Key("model-sheet-scope-scroll-"+keyID)).FillWidth().
						TrackScroll(scopeScrollSt).ScrollbarAxes(false, false)
					applyHorizontalScrollFadeMask(sc, scopeScrollSt)
					sc.Children(func() {
						ui.Row(c).Gap(6).Padding(1, 2).AlignItems(ui.Center).Children(func() {
							renderSheetPill := func(pillKey, scopeID, label string, icon iconRef, isStar bool, badge int, locked bool) {
								active := scope == scopeID && q == ""
								pill := ui.ButtonBase(c.Key(pillKey)).Height(34).Padding(0, 12).Radius(17).Gap(5).
									Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
									Label(label).AccessSelected(active).Disabled(locked)
								iconCol := tones.Tertiary
								txtCol := tones.Secondary
								if locked {
									pill.Opacity(0.42)
								} else if pill.Pressed() {
									pill.Background(p.Pressed)
									txtCol = p.Text
								} else if active {
									pill.Background(surf.SegmentActiveBg).Border(1, p.Accent.Alpha(0.35))
									iconCol = p.Accent
									txtCol = p.Text
								} else {
									pill.Background(surf.SegmentTrackBg)
								}
								if !locked {
									applyTouchPressScale(c, pill, 0.95, disableMotion)
								}
								pill.Children(func() {
									if isStar {
										icon.standardView(c, iconCol).Shrink(0)
									} else {
										icon.drawView(c, 13, iconCol, 0, false).Shrink(0)
									}
									lbl := ui.Text(c, label).FontSize(12.5).SingleLine().TextColor(txtCol)
									if active {
										lbl.FontWeight(600)
									}
									if badge > 0 {
										ui.Text(c, strconv.Itoa(badge)).FontSize(11).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine()
									}
								})
								pill.OnClick(func() {
									a.touchHapticSelection(c)
									*st.query = ""
									*searchFocused = false
									setScope(scopeID, true)
								})
							}

							favStar := agentStarOutlineIcon
							if usableFavCount > 0 || scope == composerScopeFavorites {
								favStar = agentStarFilledIcon
							}
							renderSheetPill("model-sheet-fav-"+keyID, composerScopeFavorites, tx.AgentModelFavorites(), favStar, true, len(favRows), false)
							if hasOrchestrations {
								renderSheetPill("model-sheet-orch-"+keyID, composerScopeOrchestration, tx.ComposerPickerOrchestration(), agentPlanRunIcon, true, len(props.orchestrations), false)
							}
							// Keep the session's active agent visible first among agent pills so users
							// immediately see which agent's models are displayed without horizontal scrolling.
							orderedAgents := make([]composerAgentSpec, 0, len(agents))
							for _, ag := range agents {
								if ag.ID == effEngine {
									orderedAgents = append(orderedAgents, ag)
								}
							}
							for _, ag := range agents {
								if ag.ID != effEngine {
									orderedAgents = append(orderedAgents, ag)
								}
							}
							for _, ag := range orderedAgents {
								locked := !canSwitchEngine && ag.ID != effEngine
								renderSheetPill("model-sheet-ag-"+keyID+"-"+ag.ID, ag.ID, ag.Label, ag.Icon, false, 0, locked)
							}
						})
					})
				}

				// In short landscape viewports (e.g. 852x393), use a side-by-side 2-column layout
				// so the effort slider and searchable model list are both immediately visible.
				if a.viewport.IsShort() && a.viewport.UsableW >= 540 {
					ui.Row(c.Key("model-effort-sheet-landscape-" + keyID)).FillWidth().Grow(1).MinHeight(0).Gap(14).Children(func() {
						ui.Scroll(c.Key("model-effort-land-left-" + keyID)).WidthPercent(44).FillHeight().MinHeight(0).Children(func() {
							ui.Column(c).FillWidth().Gap(8).Padding(0, 0, 8, 0).Children(func() {
								renderEffortSection(false)
							})
						})
						ui.Box(c).Width(0.5).FillHeight().Shrink(0).Background(surf.PopoverBorder)
						ui.Column(c.Key("model-effort-land-right-" + keyID)).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Gap(8).Children(func() {
							renderSheetScopePills()
							renderSearchBar()
							ui.Scroll(c.Key("model-effort-land-rows-" + keyID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
								ui.Column(c).FillWidth().Gap(3).Padding(0, 0, 8, 0).Children(renderRows)
							})
						})
					})
					return
				}

				// Keep ONE stable parent tree across keyboard/search transitions so the search input
				// never remounts or triggers focus loops. When searching on mobile, collapse the
				// effort slider & scope tabs so the search bar rises to the top and search results
				// get the full viewport above the soft keyboard.
				ui.Column(c.Key("model-effort-sheet-top-" + keyID)).FillWidth().Shrink(0).Gap(8).Children(func() {
					if !sheetSearchActive {
						renderEffortSection(false)
						ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder)
						renderSheetScopePills()
					}
					renderSearchBar()
				})
				ui.Scroll(c.Key("model-effort-sheet-scroll-"+keyID)).FillWidth().Grow(1).MinHeight(0).ScrollbarAxes(false, true).Children(func() {
					ui.Column(c).FillWidth().Gap(4).Padding(2, 0, 14, 0).Children(renderRows)
				})
				return
			}

			if !*st.listOpen && props.activeOrchestrationID == "" {
				renderEffortSection(true)
				return
			}

			railW := float32(138)
			measureRailLabel := func(lbl string) {
				if lbl == "" {
					return
				}
				w, _ := c.MeasureText(0, ui.Span{Text: lbl, Size: 12, Weight: 600})
				if need := w + 70; need > railW {
					railW = need
				}
			}
			measureRailLabel(tx.AgentModelFavorites())
			if hasOrchestrations {
				measureRailLabel(tx.ComposerPickerOrchestration())
			}
			for _, ag := range agents {
				measureRailLabel(ag.Label)
			}
			if railW > 180 {
				railW = 180
			}

			winW, winH := c.Size()
			panelMaxH := min(float32(396), max(float32(256), winH*0.58))
			panelMaxW := max(float32(512), min(float32(840), winW-24))
			panelW := max(float32(512), railW+374)
			for _, row := range visibleRows {
				lblW, _ := c.MeasureText(0, ui.Span{Text: row.Label, Size: 12.5, Weight: 600})
				textW := lblW
				if row.Subtitle != "" {
					subW, _ := c.MeasureText(0, ui.Span{Text: row.Subtitle, Size: 11})
					if subW > textW {
						textW = subW
					}
				}
				// Left rail (railW) + right pane padding (14) + row padding/star/gaps (44) + item padding/icon/check/spacer (64).
				rowNeed := railW + 122 + textW
				if row.IsOrchestration && props.onConfigureOrchestration != nil {
					rowNeed += 28
				}
				if row.ShowAgent && row.AgentLabel != "" {
					agW, _ := c.MeasureText(0, ui.Span{Text: row.AgentLabel, Size: 10.5})
					rowNeed += agW + 6
				}
				if agentSliceHasModality(row.Modalities, "image") {
					rowNeed += 20
				}
				if agentSliceHasModality(row.Modalities, "audio") {
					rowNeed += 20
				}
				rowNeed += 26 // ⌘1..9 shortcut room
				if rowNeed > panelW {
					panelW = rowNeed
				}
			}
			if panelW > panelMaxW {
				panelW = panelMaxW
			}
			panel.Row().Width(panelW).MaxWidthPercent(95).MaxHeight(panelMaxH).AlignItems(ui.Stretch).Margin(4, 0, 4, 0).Padding(0).Gap(0).Radius(14).Clip().
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 8, 26, 0, ui.RGBA(0, 0, 0, 0.24)).AttachEdgeMargin(10).
				AttachTo(anchor, attachFrom, attachTo).
				Label(tx.AgentModelPickerLabel())
			now := c.Now()

			// Left Navigation Rail: [Back to Effort] -> ★ Favorites -> [Orchestration] -> Scalable Vertical Agent List.
			ui.Column(c.Key("model-picker-rail-"+keyID)).Width(railW).Shrink(0).
				Padding(7, 6).Gap(4).
				Background(p.SurfaceSubtle.Alpha(0.45)).
				BorderWidth(0, 1, 0, 0).BorderColor(surf.PopoverBorder).Children(func() {
				if props.activeOrchestrationID == "" {
					backLbl := tx.ComposerPickerBackEffort()
					if effortShort := agentEffortLabel(tx, shownEffort); effortShort != "" {
						backLbl = tx.ComposerPickerBackEffortFmt(effortShort)
					}
					backBtn := ui.ButtonBase(c.Key("model-back-effort-"+keyID)).
						FillWidth().Height(26).Padding(0, 6).Radius(6).Gap(3).
						AlignItems(ui.Center).Justify(ui.Start).
						Label(backLbl)
					if backBtn.Pressed() {
						backBtn.Background(p.Pressed)
					} else if backBtn.Hovered() {
						backBtn.Background(surf.RowHover)
					}
					backBtn.Children(func() {
						renderAgentDisclosureChevron(c, 11, 0.85, 180, tones.Tertiary)
						ui.Text(c, backLbl).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					})
					backBtn.OnClick(func() {
						*st.listOpen = false
						*st.query = ""
					})

					ui.Box(c).Height(1).FillWidth().Margin(1, 2).Background(surf.PopoverBorder)
				}

				// Primary Cross-Agent Favorites Item.
				favActive := scope == composerScopeFavorites && q == ""
				favBtn := ui.ButtonBase(c.Key("model-tab-fav-"+keyID)).
					FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).
					AlignItems(ui.Center).Justify(ui.Start).
					Label(tx.AgentModelFavorites()).AccessSelected(favActive)
				favIcon := agentStarOutlineIcon
				favIconCol := tones.Tertiary
				favTxtCol := tones.Secondary
				if len(favRows) > 0 || favActive {
					favIcon = agentStarFilledIcon
				}
				if favActive {
					favBtn.Background(surf.SegmentActiveBg)
					favIconCol = p.Accent
					favTxtCol = p.Text
				} else if len(favRows) > 0 {
					favIconCol = p.Accent.Alpha(0.85)
				}
				if !favActive && favBtn.Pressed() {
					favBtn.Background(p.Pressed)
				} else if !favActive && favBtn.Hovered() {
					favBtn.Background(surf.RowHover)
				}
				favBtn.Children(func() {
					favIcon.standardView(c, favIconCol).Shrink(0)
					lbl := ui.Text(c, tx.AgentModelFavorites()).FontSize(12).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(favTxtCol)
					if favActive {
						lbl.FontWeight(600)
					}
					ui.Box(c).Grow(1)
					if len(favRows) > 0 {
						ui.Text(c, strconv.Itoa(len(favRows))).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
					}
				})
				favBtn.OnClick(func() {
					*st.query = ""
					setScope(composerScopeFavorites, true)
				})

				if hasOrchestrations {
					orchActiveTab := scope == composerScopeOrchestration && q == ""
					orchBound := props.activeOrchestrationID != ""
					orchBtn := ui.ButtonBase(c.Key("model-tab-orch-"+keyID)).
						FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).
						AlignItems(ui.Center).Justify(ui.Start).
						Label(tx.ComposerPickerOrchestration()).AccessSelected(orchActiveTab)
					orchIconCol := tones.Secondary
					orchTxtCol := tones.Secondary
					if orchActiveTab {
						orchBtn.Background(surf.SegmentActiveBg)
						orchIconCol = p.Accent
						orchTxtCol = p.Text
					} else if orchBtn.Pressed() {
						orchBtn.Background(p.Pressed)
					} else if orchBtn.Hovered() {
						orchBtn.Background(surf.RowHover)
					}
					orchBtn.Children(func() {
						agentPlanRunIcon.standardView(c, orchIconCol).Shrink(0)
						lbl := ui.Text(c, tx.ComposerPickerOrchestration()).FontSize(12).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(orchTxtCol)
						if orchActiveTab {
							lbl.FontWeight(600)
						}
						ui.Box(c).Grow(1)
						if orchBound {
							ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent).Shrink(0)
						}
					})
					orchBtn.OnClick(func() {
						*st.query = ""
						setScope(composerScopeOrchestration, true)
					})
				}

				// Scalable Vertical Agents Section.
				ui.Row(c).FillWidth().Padding(5, 8, 1, 8).Children(func() {
					ui.Text(c, tx.ComposerPickerAgentsSection()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
				})

				railMaxH := max(float32(84), panelMaxH-106)
				if hasOrchestrations {
					railMaxH = max(float32(72), panelMaxH-138)
				}
				ui.Scroll(c.Key("model-picker-agent-scroll-" + keyID)).FillWidth().Grow(1).MinHeight(0).MaxHeight(railMaxH).Children(func() {
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						for _, ag := range agents {
							agSpec := ag
							agSelected := scope == agSpec.ID && q == ""
							agBound := props.activeOrchestrationID == "" && agSpec.ID == effEngine
							locked := !canSwitchEngine && agSpec.ID != effEngine

							agBtn := ui.ButtonBase(c.Key("composer-agent-rail-"+keyID+"-"+agSpec.ID)).
								FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).
								AlignItems(ui.Center).Justify(ui.Start).
								Label(agSpec.Label).AccessSelected(agSelected).Disabled(locked)
							iconCol := tones.Secondary
							txtCol := tones.Secondary
							if locked {
								agBtn.Opacity(0.40).Tooltip(tx.ComposerPickerAgentLockedFmt(activeAgentLabel))
							} else if agSelected {
								agBtn.Background(surf.SegmentActiveBg)
								iconCol = p.Accent
								txtCol = p.Text
							} else if agBtn.Pressed() {
								agBtn.Background(p.Pressed)
							} else if agBtn.Hovered() {
								agBtn.Background(surf.RowHover)
							}
							agBtn.Children(func() {
								agSpec.Icon.drawView(c, 13, iconCol, 0, false).Shrink(0)
								lbl := ui.Text(c, agSpec.Label).FontSize(12).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(txtCol)
								if agSelected {
									lbl.FontWeight(600)
								}
								ui.Box(c).Grow(1)
								if agBound {
									ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent).Shrink(0)
								}
							})
							agBtn.OnClick(func() {
								*st.query = ""
								setScope(agSpec.ID, true)
							})
						}
					})
				})
			})

			// Right Content Pane: Search + Scrollable Model Rows with subtle pointer-only crossfade.
			rightPane := ui.Column(c.Key("model-picker-right-"+keyID)).Grow(1).MinWidth(0).
				Padding(7, 6, 7, 8).Gap(6)
			if !disableMotion && !(*st.stageChangedAt).IsZero() {
				elapsed := now.Sub(*st.stageChangedAt).Seconds()
				if elapsed >= 0 && elapsed < 0.11 {
					tFrac := float32(1 - math.Pow(1-elapsed/0.11, 2))
					rightPane.Opacity(0.76 + 0.24*tFrac)
					c.AnimationFrame()
				} else {
					*st.stageChangedAt = time.Time{}
				}
			}
			rightPane.Children(func() {
				renderSearchBar()
				scrollMaxH := max(float32(96), panelMaxH-52)
				ui.Scroll(c.Key("model-picker-scroll-" + keyID)).FillWidth().Grow(1).MinHeight(0).MaxHeight(scrollMaxH).Children(func() {
					ui.Column(c).FillWidth().Gap(2).Children(renderRows)
				})
			})
		})
}

func (a *app) agentApplyModelOverride(tx locales.Messages, pv *agentPaneView, modelID string) {
	if pv == nil {
		return
	}
	pv.modelOverride = modelID
	if pv.effortOverride != "" {
		valid := false
		for _, opt := range a.agentEffortSelectOptions(tx, modelID) {
			if opt.Value == pv.effortOverride {
				valid = true
				break
			}
		}
		if !valid {
			pv.effortOverride = ""
		}
	}
}

func (a *app) agentModelDisplayLabel(tx locales.Messages, modelID string) string {
	opts := a.agentModelSelectOptions(tx)
	if modelID != "" {
		for _, opt := range opts {
			if opt.Value == modelID {
				return opt.Label
			}
		}
		return modelID
	}
	for _, m := range a.agent.daemon.Models {
		if m.IsDefault {
			if name := strings.TrimSpace(m.DisplayName); name != "" {
				return name
			}
			return m.Model
		}
	}
	return tx.AgentModelDefault()
}

func (a *app) agentModelSelectOptions(tx locales.Messages) []selectOption {
	opts := []selectOption{{Value: "", Label: tx.AgentModelDefault()}}
	for _, m := range a.agent.daemon.Models {
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = m.Model
		}
		opts = append(opts, selectOption{Value: m.Model, Label: name})
	}
	return opts
}

func (a *app) agentModelOption(modelID string) (agentsvc.ModelOption, bool) {
	return agentsvc.FindModelOption(a.agent.daemon.Models, modelID)
}

func (a *app) agentDefaultEffortForModel(modelID string) string {
	if m, ok := a.agentModelOption(modelID); ok && strings.TrimSpace(m.DefaultReasoningEffort) != "" {
		return strings.TrimSpace(m.DefaultReasoningEffort)
	}
	return "medium"
}

func agentEffortLabel(tx locales.Messages, effort string) string {
	switch effort {
	case "none":
		return tx.AgentEffortNone()
	case "minimal":
		return tx.AgentEffortMinimal()
	case "low":
		return tx.AgentEffortLow()
	case "medium":
		return tx.AgentEffortMedium()
	case "high":
		return tx.AgentEffortHigh()
	case "xhigh":
		return tx.AgentEffortXHigh()
	case "max":
		return tx.AgentEffortMax()
	case "ultra":
		return tx.AgentEffortUltra()
	case "ultrathink":
		return tx.AgentEffortUltrathink()
	case "ultracode":
		return tx.AgentEffortUltracode()
	default:
		return effort
	}
}

func (a *app) agentEffortSelectOptions(tx locales.Messages, modelID string) []selectOption {
	efforts := []string{"low", "medium", "high", "xhigh"}
	var customLabels map[string]string
	if m, ok := a.agentModelOption(modelID); ok {
		if len(m.SupportedEfforts) > 0 {
			efforts = m.SupportedEfforts
		}
		customLabels = m.EffortLabels
	}
	seen := make(map[string]bool, len(efforts))
	out := make([]selectOption, 0, len(efforts))
	for _, raw := range efforts {
		e := strings.TrimSpace(raw)
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		lbl := agentEffortLabel(tx, e)
		if customLabels != nil {
			if cl := strings.TrimSpace(customLabels[e]); cl != "" {
				lbl = cl
			}
		}
		out = append(out, selectOption{Value: e, Label: lbl})
	}
	return out
}

func firstSingleLine(s string) string {
	for _, rawLine := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if trimmed == "" {
			continue
		}
		return strings.Join(strings.Fields(trimmed), " ")
	}
	return ""
}

func cleanSummaryLine(s string) string {
	line := firstSingleLine(s)
	if line == "" {
		return ""
	}
	for {
		prev := line
		trimmed := strings.TrimLeft(line, "#")
		if len(trimmed) < len(line) && strings.HasPrefix(trimmed, " ") {
			line = strings.TrimSpace(trimmed)
		}
		switch {
		case strings.HasPrefix(line, "> "):
			line = strings.TrimSpace(line[2:])
		case strings.HasPrefix(line, "- "):
			line = strings.TrimSpace(line[2:])
		case strings.HasPrefix(line, "* "):
			line = strings.TrimSpace(line[2:])
		case strings.HasPrefix(line, "+ "):
			line = strings.TrimSpace(line[2:])
		}
		if line == prev {
			break
		}
	}
	line = strings.ReplaceAll(line, "**", "")
	line = strings.ReplaceAll(line, "__", "")
	line = strings.ReplaceAll(line, "`", "")
	return strings.TrimSpace(line)
}

func firstDiffNewLine(diff string) int {
	for _, line := range strings.Split(diff, "\n") {
		if !strings.HasPrefix(line, "@@ ") {
			continue
		}
		plus := strings.Index(line, " +")
		if plus < 0 {
			continue
		}
		rest := line[plus+2:]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end > 0 {
			if n, err := strconv.Atoi(rest[:end]); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

func formatDurationSeconds(ms int64) string {
	if ms <= 0 {
		return "0"
	}
	sec := int(math.Round(float64(ms) / 1000.0))
	if sec < 1 {
		sec = 1
	}
	return strconv.Itoa(sec)
}
