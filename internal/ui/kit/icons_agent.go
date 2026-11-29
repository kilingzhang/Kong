package kit

import (
	"kong/internal/agentproto"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

// Shared agent timeline, tool-card, and navigation icons.
var (
	AgentFolderIcon = IconRef{
		Symbol: "folder",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 4.25A1.5 1.5 0 0 1 3.25 2.75h2.72a1.25 1.25 0 0 1 .95.44l.83.97a.75.75 0 0 0 .57.26h4.43a1.5 1.5 0 0 1 1.5 1.5v6.08a1.5 1.5 0 0 1-1.5 1.5H3.25a1.5 1.5 0 0 1-1.5-1.5V4.25z"/>` +
				`</svg>`,
		)),
	}
	AgentCheckIcon = IconRef{
		Symbol: "checkmark",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.4 8.3l3 3.1 6.2-6.6"/>` +
				`</svg>`,
		)),
	}
	AgentSettleCheckIcon = IconRef{
		Symbol: "checkmark.circle",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.6"/>` +
				`<path d="M5.6 8.2l1.6 1.7 3.3-3.5"/>` +
				`</svg>`,
		)),
	}
	AgentVisionIcon = IconRef{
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
	AgentGoalIcon = IconRef{
		Symbol: "target",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<circle cx="8" cy="8" r="5.75"/><circle cx="8" cy="8" r="3.1"/><circle cx="8" cy="8" r="0.9" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	AgentTerminalIcon = IconRef{
		Symbol: "terminal",
		Weight: sfsymbols.Regular,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="2.2"/>` +
				`<path d="M5 6.1L7.3 8 5 9.9M8.3 9.9h2.7"/>` +
				`</svg>`,
		)),
	}
	AgentMcpIcon  = ExtensionIcon
	AgentPlanIcon = IconRef{
		Symbol: "checklist",
		Weight: sfsymbols.Regular,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 5.2l1.3 1.3 2.3-2.5M8.5 5.2h4.5M3 10.6l1.3 1.3 2.3-2.5M8.5 10.6h4.5"/>` +
				`</svg>`,
		)),
	}
	AgentCollabIcon = IconRef{
		Symbol: "person.2",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="6" cy="5.5" r="2.1"/>` +
				`<path d="M2.3 12.6c.4-2 2-3.2 3.7-3.2s3.3 1.2 3.7 3.2"/>` +
				`<circle cx="10.8" cy="6" r="1.7"/>` +
				`<path d="M11 9.6c1.4.2 2.5 1.2 2.8 2.8"/>` +
				`</svg>`,
		)),
	}
	AgentMoreChevDn = IconRef{
		Symbol: "chevron.down",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.8 6L8 10.2 12.2 6"/>` +
				`</svg>`,
		)),
	}
	AgentMoreChevUp = IconRef{
		Symbol: "chevron.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.8 10.2L8 6l4.2 4.2"/>` +
				`</svg>`,
		)),
	}
	AgentPlanRunIcon = IconRef{
		Symbol: "arrow.trianglehead.2.clockwise",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.5 5.4A5 5 0 0 0 3.7 5.2M3.5 10.6a5 5 0 0 0 8.8.2"/>` +
				`<path d="M10.4 5.5h2.3V3.2M5.6 10.5H3.3v2.3"/>` +
				`</svg>`,
		)),
	}
	AgentCompactIcon = IconRef{
		Symbol: "arrow.down.right.and.arrow.up.left",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 3l3.6 3.6M6.6 3.6v3H3.6M13 13L9.4 9.4M9.4 12.4v-3h3"/>` +
				`</svg>`,
		)),
	}
	AgentStopIcon = IconRef{
		Symbol: "stop.fill",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="3.25" y="3.25" width="9.5" height="9.5" rx="2"/>` +
				`</svg>`,
		)),
	}
	AgentForkIcon = IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="4.5" cy="4.25" r="1.5"/>` +
				`<circle cx="11.5" cy="4.25" r="1.5"/>` +
				`<circle cx="8" cy="11.75" r="1.5"/>` +
				`<path d="M4.5 5.75v1a2 2 0 0 0 2 2h3a2 2 0 0 0 2-2v-1"/>` +
				`<path d="M8 8.75v1.5"/>` +
				`</svg>`,
		)),
	}
	AgentSideChatIcon = IconRef{
		Symbol: "bubble.left.and.bubble.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.5 1.5 0 0 1 4 2.25h5.5A1.5 1.5 0 0 1 11 3.75v3.5a1.5 1.5 0 0 1-1.5 1.5H5.75l-2.25 1.75v-1.75H4a1.5 1.5 0 0 1-1.5-1.5z"/>` +
				`<path d="M11 6h1.25a1.5 1.5 0 0 1 1.5 1.5v3.25a1.5 1.5 0 0 1-1.5 1.5h-.25v1.75L9.75 12.25H7.25A1.5 1.5 0 0 1 5.75 10.75"/>` +
				`</svg>`,
		)),
	}
)

// ToolFileIcon picks the icon for a path shown in tool-card badges or nav menus.
func ToolFileIcon(path string) IconRef {
	if agentproto.IsAudioAttachmentExt(path) {
		return AudioWaveIcon
	}
	if IsImageFileExt(path) {
		return AgentVisionIcon
	}
	return FileDocIcon
}
