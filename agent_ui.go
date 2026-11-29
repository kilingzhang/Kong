package main

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"strings"
	"time"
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

func (a *app) agentSidebarTextTones(t *ui.Theme, p kit.Palette) agentSidebarTones {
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

func (a *app) agentChatTones(t *ui.Theme, p kit.Palette) agentTones {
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
	agentChevronRight = kit.IconRef{
		Symbol: "chevron.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 3.8L10.2 8 6 12.2"/>` +
				`</svg>`,
		)),
	}
	agentTraceChevronRight = kit.IconRef{
		Symbol: "chevron.right",
		Weight: sfsymbols.Light,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.2 4.3L9.9 8l-3.7 3.7"/>` +
				`</svg>`,
		)),
	}
	agentFolderIcon = kit.IconRef{
		Symbol: "folder",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 4.25A1.5 1.5 0 0 1 3.25 2.75h2.72a1.25 1.25 0 0 1 .95.44l.83.97a.75.75 0 0 0 .57.26h4.43a1.5 1.5 0 0 1 1.5 1.5v6.08a1.5 1.5 0 0 1-1.5 1.5H3.25a1.5 1.5 0 0 1-1.5-1.5V4.25z"/>` +
				`</svg>`,
		)),
	}
	agentSendIcon = kit.IconRef{
		Symbol: "arrow.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 12.5V3.5M4.2 7.2L8 3.4l3.8 3.8"/>` +
				`</svg>`,
		)),
	}
	agentQueueIcon = kit.IconRef{
		Symbol: "list.number",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.2 4.2h7M6.2 8h7M6.2 11.8h7"/>` +
				`<circle cx="3.2" cy="4.2" r="0.7" fill="currentColor" stroke="none"/>` +
				`<circle cx="3.2" cy="8" r="0.7" fill="currentColor" stroke="none"/>` +
				`<circle cx="3.2" cy="11.8" r="0.7" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	agentSteerIcon = kit.IconRef{
		Symbol: "arrow.turn.left.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.5 12H8.5a2 2 0 0 1-2-2V3.8"/>` +
				`<path d="M3.5 6.8L6.5 3.8l3 3"/>` +
				`</svg>`,
		)),
	}
	agentStopIcon = kit.IconRef{
		Symbol: "stop.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="3.25" y="3.25" width="9.5" height="9.5" rx="2"/>` +
				`</svg>`,
		)),
	}
	agentBranchIcon = kit.IconRef{
		Symbol: "arrow.triangle.branch",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="5" cy="3.8" r="1.6"/>` +
				`<circle cx="5" cy="12.2" r="1.6"/>` +
				`<circle cx="11.2" cy="5.5" r="1.6"/>` +
				`<path d="M5 5.4v5.2M11.2 7.1c0 2.4-6.2 1.6-6.2 3.5"/>` +
				`</svg>`,
		)),
	}
	agentShieldWriteIcon = kit.IconRef{
		Symbol: "checkmark.shield",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<path d="M5.6 8.1l1.7 1.7 3.2-3.4"/>` +
				`</svg>`,
		)),
	}
	agentShieldReadIcon = kit.IconRef{
		Symbol: "lock.shield",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<rect x="5.9" y="7.2" width="4.2" height="3.1" rx="0.8"/>` +
				`<path d="M6.8 7.2V6.1a1.2 1.2 0 0 1 2.4 0v1.1"/>` +
				`</svg>`,
		)),
	}
	agentShieldFullIcon = kit.IconRef{
		Symbol: "exclamationmark.shield",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<path d="M8 5.1v3.2"/>` +
				`<circle cx="8" cy="10.8" r="0.65" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	agentSearchIcon = kit.IconRef{
		Symbol: "magnifyingglass",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="7" cy="7" r="4.3"/>` +
				`<path d="M10.3 10.3L13.6 13.6"/>` +
				`</svg>`,
		)),
	}
	agentListFilterIcon = kit.IconRef{
		Symbol: "line.3.horizontal.decrease",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M4.5 8h7M6.5 11.8h3"/>` +
				`</svg>`,
		)),
	}
	agentFolderPlusIcon = kit.IconRef{
		Symbol: "folder.badge.plus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 4.25A1.5 1.5 0 0 1 3.25 2.75h2.72a1.25 1.25 0 0 1 .95.44l.83.97a.75.75 0 0 0 .57.26h4.43a1.5 1.5 0 0 1 1.5 1.5v1.4"/>` +
				`<path d="M1.75 5.2v6.65a1.5 1.5 0 0 0 1.5 1.5h5.1"/>` +
				`<path d="M11.75 9.2v4.6M9.45 11.5h4.6"/>` +
				`</svg>`,
		)),
	}
	agentSquarePenIcon = kit.IconRef{
		Symbol: "square.and.pencil",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.4 2.75H4a1.5 1.5 0 0 0-1.5 1.5v7.75a1.5 1.5 0 0 0 1.5 1.5h7.75a1.5 1.5 0 0 0 1.5-1.5V6.6"/>` +
				`<path d="M12.8 2.2a1.2 1.2 0 0 1 1.7 1.7L8.1 10.3l-2.3.6.6-2.3 6.4-6.4z"/>` +
				`</svg>`,
		)),
	}
	agentPinIcon = kit.IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 2.75h4.5l-.6 3.55 1.85 1.85v1.1H4.5v-1.1l1.85-1.85-.6-3.55z"/>` +
				`<path d="M8 9.25v4"/>` +
				`</svg>`,
		)),
	}
	agentPinFillIcon = kit.IconRef{
		Symbol: "pin.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor" stroke="currentColor" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 2.4h4l-.65 3.6 2 2v1H4.65v-1l2-2L6 2.4z"/>` +
				`<path d="M8 9v4.6" fill="none" stroke-width="1.4"/>` +
				`</svg>`,
		)),
	}
	agentPinSlashIcon = kit.IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 2.75h4.5l-.6 3.55 1.6 1.6"/>` +
				`<path d="M4.5 9.25h4.6M8 9.25v4M2.75 2.75l10.5 10.5"/>` +
				`</svg>`,
		)),
	}
	agentCheckIcon = kit.IconRef{
		Symbol: "checkmark",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.4 8.3l3 3.1 6.2-6.6"/>` +
				`</svg>`,
		)),
	}
	agentSunIcon = kit.IconRef{
		Symbol: "sun.max",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="3"/>` +
				`<path d="M8 1.8v1.4M8 12.8v1.4M1.8 8h1.4M12.8 8h1.4M3.6 3.6l1 1M11.4 11.4l1 1M12.4 3.6l-1 1M4.6 11.4l-1 1"/>` +
				`</svg>`,
		)),
	}
	agentMoonIcon = kit.IconRef{
		Symbol: "moon",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.9 10.2A5.2 5.2 0 0 1 5.8 3.1a5.4 5.4 0 1 0 7.1 7.1z"/>` +
				`</svg>`,
		)),
	}
	agentSettleCheckIcon = kit.IconRef{
		Symbol: "checkmark.circle",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.6"/>` +
				`<path d="M5.6 8.2l1.6 1.7 3.3-3.5"/>` +
				`</svg>`,
		)),
	}
	agentMarkUnreadIcon = kit.IconRef{
		Symbol: "message.badge",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8.6 2.8H4.2A2.2 2.2 0 0 0 2 5v5a2.2 2.2 0 0 0 2.2 2.2h1.3L8 14.3l2.5-2.1h1.3A2.2 2.2 0 0 0 14 10V7.2"/>` +
				`<circle cx="12.4" cy="3.6" r="1.5" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	agentMarkReadIcon = kit.IconRef{
		Symbol: "checkmark.message",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.2 2.8h7.6A2.2 2.2 0 0 1 14 5v5a2.2 2.2 0 0 1-2.2 2.2h-1.3L8 14.3l-2.5-2.1H4.2A2.2 2.2 0 0 1 2 10V5a2.2 2.2 0 0 1 2.2-2.2z"/>` +
				`<path d="M5.7 7.6l1.5 1.5 3.1-3.2"/>` +
				`</svg>`,
		)),
	}
	agentOlderClockIcon = kit.IconRef{
		Symbol: "clock",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.6"/>` +
				`<path d="M8 4.8v3.3l2.2 1.4"/>` +
				`</svg>`,
		)),
	}
	navBackIcon = kit.IconRef{
		Symbol: "arrow.left",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.75 8H3.4M7.2 4.1L3.3 8l3.9 3.9"/>` +
				`</svg>`,
		)),
	}
	navForwardIcon = kit.IconRef{
		Symbol: "arrow.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.25 8h9.35M8.8 4.1L12.7 8l-3.9 3.9"/>` +
				`</svg>`,
		)),
	}
	agentSparkIcon = kit.IconRef{
		Symbol: "sparkle",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M8 1.8v12.4M1.8 8h12.4M3.6 3.6l8.8 8.8M12.4 3.6l-8.8 8.8"/>` +
				`</svg>`,
		)),
	}
	agentPaperclipIcon = kit.IconRef{
		Symbol: "paperclip",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M11.6 5.2L6.3 10.5a2 2 0 1 1-2.8-2.8l5.8-5.8a3.2 3.2 0 0 1 4.5 4.5l-5.8 5.8a4.4 4.4 0 0 1-6.2-6.2l5-5"/>` +
				`</svg>`,
		)),
	}
	agentMicIcon = kit.IconRef{
		Symbol: "mic",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="5.75" y="1.75" width="4.5" height="7.5" rx="2.25"/>` +
				`<path d="M3.25 7.5a4.75 4.75 0 0 0 9.5 0M8 12.25v2.25M5.5 14.5h5"/>` +
				`</svg>`,
		)),
	}
	agentPlayIcon = kit.IconRef{
		Symbol: "play.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M4.2 3.1a.9.9 0 0 1 1.36-.77l7.5 4.65a.9.9 0 0 1 0 1.54l-7.5 4.65A.9.9 0 0 1 4.2 12.4V3.1z"/>` +
				`</svg>`,
		)),
	}
	agentPauseIcon = kit.IconRef{
		Symbol: "pause.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="3.5" y="2.5" width="3" height="11" rx="1"/>` +
				`<rect x="9.5" y="2.5" width="3" height="11" rx="1"/>` +
				`</svg>`,
		)),
	}
	agentAudioWaveIcon = kit.IconRef{
		Symbol: "waveform",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M2.25 6.5v3M5 4.25v7.5M8 2.25v11.5M11 4.25v7.5M13.75 6.5v3"/>` +
				`</svg>`,
		)),
	}
	agentVisionIcon = kit.IconRef{
		Symbol: "photo",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="2"/>` +
				`<circle cx="5.5" cy="6" r="1"/>` +
				`<path d="M2.5 11.5l3.3-3.1a.8.8 0 0 1 1.1 0L9.2 10.7l1.5-1.4a.8.8 0 0 1 1.1 0L13.5 11"/>` +
				`</svg>`,
		)),
	}

	agentBoltIcon = kit.IconRef{
		Symbol: "bolt.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M9.1 1.6L3.4 9.1h4.1l-.7 5.3 5.8-7.5H8.5l.6-5.3z"/>` +
				`</svg>`,
		)),
	}
	agentBoltOutlineIcon = kit.IconRef{
		Symbol: "bolt",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M9.1 1.9L3.7 9h3.9l-.6 5.1L12.3 7H8.4l.7-5.1z"/>` +
				`</svg>`,
		)),
	}
	agentResetIcon = kit.IconRef{
		Symbol: "arrow.counterclockwise",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.1 6.5A5.2 5.2 0 1 1 3.7 11"/>` +
				`<path d="M2.6 3.5v3.2h3.2"/>` +
				`</svg>`,
		)),
	}
	agentStarOutlineIcon = kit.IconRef{
		Symbol: "star",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M8 1.9l1.85 3.76 4.15.6-3 2.93.7 4.13L8 11.38l-3.7 1.94.7-4.13-3-2.93 4.15-.6L8 1.9z"/>` +
				`</svg>`,
		)),
	}
	agentStarFilledIcon = kit.IconRef{
		Symbol: "star.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M8 1.7l1.95 3.95 4.35.63-3.15 3.07.74 4.34L8 11.64l-3.89 2.05.74-4.34L1.7 6.28l4.35-.63L8 1.7z"/>` +
				`</svg>`,
		)),
	}
	agentPromptTraceIcon = kit.IconRef{
		Symbol: "list.bullet.indent",
		Weight: sfsymbols.Regular,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M2.5 8h.01M5 8h8.5M2.5 11.8h.01M5 11.8h6.5"/>` +
				`</svg>`,
		)),
	}
)

func (a *app) agentMotionDisabled(c *ui.Context) bool {
	if a != nil && a.motion == int(kit.MotionOff) {
		return true
	}
	return c != nil && (c.Preferences().ReduceMotion || c.Instant())
}

func (a *app) agentDisclosureAnim() ui.Animation {
	return kit.MotionDisclosureAnimForMode(kit.MotionMode(a.motion))
}

func (a *app) agentScrollGlideAnim() ui.Animation {
	return kit.MotionScrollGlideAnimForMode(kit.MotionMode(a.motion))
}

func (a *app) agentProgress(el ui.Element, key string, open bool, c *ui.Context) float32 {
	if a.agentMotionDisabled(c) {
		return el.Jump(key, kit.BoolToFloat(open))
	}
	return el.AnimateTo(key, kit.BoolToFloat(open), a.agentDisclosureAnim())
}

func (a *app) renderAgentSidebarBody(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, wl *workspaceLayout, topPadding float32) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	sideTones := a.agentSidebarTextTones(t, p)
	activeSessionID := a.activeSidebarSessionID(wl)

	a.agent.sidebarShelves.hoveredSessionID = ""
	a.agent.sidebarShelves.hoveredProjectID = ""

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
			list := agentSidebarScroll(c, "sidebar-projects-scroll", &a.agent.sidebarShelves.sidebarListScroll)
			previews := agentSidebarPreviewRequests{}
			if a.useTouchUI(c) && list.PullToRefresh(&a.agent.sidebarShelves.sidebarRefresh) {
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
			scrollY := a.agent.sidebarShelves.sidebarListScroll.Y
			listPadBottom := float32(0)
			if kit.UsesTouchControls(c) {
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
					baseSec := agentSidebarSectionArgs{
						t: t, p: p, sideTones: sideTones, m: m, tx: tx,
						activeSessionID: activeSessionID, previews: &previews,
						scrollY: scrollY, viewH: viewportH,
					}
					if len(pinned) > 0 {
						sec := baseSec
						sec.sessions, sec.sectionY = pinned, curY
						a.renderAgentPinnedShelf(c, sec)
						curY += hdrH + float32(len(pinned))*(rowH+shelfGap) + listGap
					}
					recSec := baseSec
					recSec.sessions, recSec.sectionY = recents, curY
					recSec.showEmptyHint = len(pinned)+len(working)+len(scheduled)+len(older)+len(settled) == 0
					a.renderAgentRecentsShelf(c, recSec)
					if len(recents) > 0 {
						curY += hdrH + float32(len(recents))*(rowH+shelfGap) + listGap
					}
					ui.Spacer(c)
					drawerHdrH := a.touchControlSize(c, agentSidebarRowHeight)
					if len(working) > 0 {
						sec := baseSec
						sec.sessions, sec.sectionY = working, curY
						a.renderAgentWorkingDrawer(c, sec)
						curY += 4 + drawerHdrH + listGap
						if a.agent.sidebarShelves.workingExpanded {
							curY += 1 + float32(len(working))*rowH + float32(max(0, len(working)-1))*2
						}
					}
					if len(scheduled) > 0 {
						sec := baseSec
						sec.sessions, sec.sectionY = scheduled, curY
						a.renderAgentScheduledDrawer(c, sec)
						curY += 4 + drawerHdrH + listGap
						if a.agent.sidebarShelves.scheduledExpanded {
							curY += 1 + float32(len(scheduled))*rowH + float32(max(0, len(scheduled)-1))*2
						}
					} else {
						a.agent.sidebarShelves.scheduledExpanded = false
					}
					if len(older) > 0 {
						sec := baseSec
						sec.sessions, sec.sectionY = older, curY
						a.renderAgentOlderDrawer(c, sec)
						curY += 4 + drawerHdrH + listGap
						if a.agent.sidebarShelves.olderExpanded {
							curY += 1 + float32(len(older))*rowH + float32(max(0, len(older)-1))*2
						}
					} else {
						a.agent.sidebarShelves.olderExpanded = false
					}
					if len(settled) > 0 || a.agent.sidebarShelves.settledExpanded {
						sec := baseSec
						sec.sessions, sec.sectionY = settled, curY
						a.renderAgentSettledDrawer(c, sec)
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
	working    []agentproto.Session
	pinned     []agentproto.Session
	recentsAll []agentproto.Session
	recents    []agentproto.Session
	scheduled  []agentproto.Session
	older      []agentproto.Session
	settled    []agentproto.Session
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

func (a *app) sidebarSessionRowHeight(c *ui.Context, m kit.UIMetrics, compact bool) float32 {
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
	mix(uint64(len(a.agent.sidebarSearch.projectFilterIDs)))
	mix(uint64(len(a.agent.sidebarSearch.machineFilterIDs)))
	// Order-independent hash for projectFilterIDs and machineFilterIDs maps.
	var filterXOR uint64
	for pid := range a.agent.sidebarSearch.projectFilterIDs {
		var ph uint64 = 14695981039346656037
		for i := 0; i < len(pid); i++ {
			ph ^= uint64(pid[i])
			ph *= 1099511628211
		}
		filterXOR ^= ph
	}
	mix(filterXOR)
	var machineXOR uint64
	for sid := range a.agent.sidebarSearch.machineFilterIDs {
		var sh uint64 = 14695981039346656037
		for i := 0; i < len(sid); i++ {
			sh ^= uint64(sid[i])
			sh *= 1099511628211
		}
		machineXOR ^= sh
	}
	mix(machineXOR)
	mix(a.confirmedOfflineRemoteHostsHash())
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
		if s.TurnStall != nil {
			flags |= 128
			mixStr(s.TurnStall.Kind)
			mix(uint64(s.TurnStall.SinceMs))
			mix(uint64(s.TurnStall.ProcessPID))
			mix(uint64(int(s.TurnStall.CPUPercent)))
			mixStr(s.TurnStall.Command)
		}
		mix(flags)
		if sv := a.agent.sessions[s.ID]; sv != nil {
			mix(uint64(len(sv.pendingRequests)))
		}
	}
	return h
}

func (a *app) agentSidebarShelfBucketsCached(now time.Time) (working, pinned, recents, scheduled, older, settled []agentproto.Session, anyRunning bool) {
	sig := a.sidebarBucketsSignature()
	ageMin := now.Unix() / 60
	cache := &a.agent.sidebarShelves.sidebarBucketsCache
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
