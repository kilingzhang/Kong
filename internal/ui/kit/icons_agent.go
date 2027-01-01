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
	AgentFolderRemoveIcon = IconRef{
		Symbol: "folder.badge.minus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 4.25A1.5 1.5 0 0 1 3.25 2.75h2.72a1.25 1.25 0 0 1 .95.44l.83.97a.75.75 0 0 0 .57.26h4.43a1.5 1.5 0 0 1 1.5 1.5v2.35M8.6 13.5H3.25a1.5 1.5 0 0 1-1.5-1.5V4.25"/>` +
				`<path d="M10.25 11.75h4.25"/>` +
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
	AgentChevronRight = IconRef{
		Symbol: "chevron.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 3.8L10.2 8 6 12.2"/>` +
				`</svg>`,
		)),
	}
	AgentTraceChevronRight = IconRef{
		Symbol: "chevron.right",
		Weight: sfsymbols.Light,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.2 4.3L9.9 8l-3.7 3.7"/>` +
				`</svg>`,
		)),
	}
	AgentTraceExternalIcon = IconRef{
		Symbol: "arrow.up.right",
		Weight: sfsymbols.Light,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.2 11.8L11.8 4.2"/>` +
				`<path d="M6.3 4.2H11.8V9.7"/>` +
				`</svg>`,
		)),
	}
	AgentSendIcon = IconRef{
		Symbol: "arrow.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 12.5V3.5M4.2 7.2L8 3.4l3.8 3.8"/>` +
				`</svg>`,
		)),
	}
	AgentQueueIcon = IconRef{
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
	AgentSteerIcon = IconRef{
		Symbol: "arrow.turn.left.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.5 12H8.5a2 2 0 0 1-2-2V3.8"/>` +
				`<path d="M3.5 6.8L6.5 3.8l3 3"/>` +
				`</svg>`,
		)),
	}
	AgentShieldWriteIcon = IconRef{
		Symbol: "checkmark.shield",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<path d="M5.6 8.1l1.7 1.7 3.2-3.4"/>` +
				`</svg>`,
		)),
	}
	AgentShieldReadIcon = IconRef{
		Symbol: "lock.shield",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<rect x="5.9" y="7.2" width="4.2" height="3.1" rx="0.8"/>` +
				`<path d="M6.8 7.2V6.1a1.2 1.2 0 0 1 2.4 0v1.1"/>` +
				`</svg>`,
		)),
	}
	AgentShieldFullIcon = IconRef{
		Symbol: "exclamationmark.shield",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.6L13 3.6v4.1c0 3.2-2.1 5.5-5 6.7-2.9-1.2-5-3.5-5-6.7V3.6L8 1.6z"/>` +
				`<path d="M8 5.1v3.2"/>` +
				`<circle cx="8" cy="10.8" r="0.65" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	AgentSearchIcon = IconRef{
		Symbol: "magnifyingglass",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="7" cy="7" r="4.3"/>` +
				`<path d="M10.3 10.3L13.6 13.6"/>` +
				`</svg>`,
		)),
	}
	AgentListFilterIcon = IconRef{
		Symbol: "line.3.horizontal.decrease",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M4.5 8h7M6.5 11.8h3"/>` +
				`</svg>`,
		)),
	}
	AgentListPlusIcon = IconRef{
		Symbol: "text.badge.plus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M2.5 8h6M2.5 11.8h6"/>` +
				`<path d="M12.2 7.6v4.6M9.9 9.9h4.6"/>` +
				`</svg>`,
		)),
	}
	AgentListMinusIcon = IconRef{
		Symbol: "text.badge.minus",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M2.5 8h6M2.5 11.8h6"/>` +
				`<path d="M9.9 9.9h4.6"/>` +
				`</svg>`,
		)),
	}
	AgentFolderPlusIcon = IconRef{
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
	AgentSquarePenIcon = IconRef{
		Symbol: "square.and.pencil",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.4 2.75H4a1.5 1.5 0 0 0-1.5 1.5v7.75a1.5 1.5 0 0 0 1.5 1.5h7.75a1.5 1.5 0 0 0 1.5-1.5V6.6"/>` +
				`<path d="M12.8 2.2a1.2 1.2 0 0 1 1.7 1.7L8.1 10.3l-2.3.6.6-2.3 6.4-6.4z"/>` +
				`</svg>`,
		)),
	}
	AgentPinIcon = IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 2.75h4.5l-.6 3.55 1.85 1.85v1.1H4.5v-1.1l1.85-1.85-.6-3.55z"/>` +
				`<path d="M8 9.25v4"/>` +
				`</svg>`,
		)),
	}
	AgentPinFillIcon = IconRef{
		Symbol: "pin.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor" stroke="currentColor" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 2.4h4l-.65 3.6 2 2v1H4.65v-1l2-2L6 2.4z"/>` +
				`<path d="M8 9v4.6" fill="none" stroke-width="1.4"/>` +
				`</svg>`,
		)),
	}
	AgentPinSlashIcon = IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 2.75h4.5l-.6 3.55 1.6 1.6"/>` +
				`<path d="M4.5 9.25h4.6M8 9.25v4M2.75 2.75l10.5 10.5"/>` +
				`</svg>`,
		)),
	}
	AgentSunIcon = IconRef{
		Symbol: "sun.max",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="3"/>` +
				`<path d="M8 1.8v1.4M8 12.8v1.4M1.8 8h1.4M12.8 8h1.4M3.6 3.6l1 1M11.4 11.4l1 1M12.4 3.6l-1 1M4.6 11.4l-1 1"/>` +
				`</svg>`,
		)),
	}
	AgentMoonIcon = IconRef{
		Symbol: "moon",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.9 10.2A5.2 5.2 0 0 1 5.8 3.1a5.4 5.4 0 1 0 7.1 7.1z"/>` +
				`</svg>`,
		)),
	}
	AgentMarkUnreadIcon = IconRef{
		Symbol: "message.badge",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8.6 2.8H4.2A2.2 2.2 0 0 0 2 5v5a2.2 2.2 0 0 0 2.2 2.2h1.3L8 14.3l2.5-2.1h1.3A2.2 2.2 0 0 0 14 10V7.2"/>` +
				`<circle cx="12.4" cy="3.6" r="1.5" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	AgentMarkReadIcon = IconRef{
		Symbol: "checkmark.message",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.2 2.8h7.6A2.2 2.2 0 0 1 14 5v5a2.2 2.2 0 0 1-2.2 2.2h-1.3L8 14.3l-2.5-2.1H4.2A2.2 2.2 0 0 1 2 10V5a2.2 2.2 0 0 1 2.2-2.2z"/>` +
				`<path d="M5.7 7.6l1.5 1.5 3.1-3.2"/>` +
				`</svg>`,
		)),
	}
	NavForwardIcon = IconRef{
		Symbol: "arrow.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.25 8h9.35M8.8 4.1L12.7 8l-3.9 3.9"/>` +
				`</svg>`,
		)),
	}
	AgentSparkIcon = IconRef{
		Symbol: "sparkle",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">` +
				`<path d="M8 1.8v12.4M1.8 8h12.4M3.6 3.6l8.8 8.8M12.4 3.6l-8.8 8.8"/>` +
				`</svg>`,
		)),
	}
	AgentPaperclipIcon = IconRef{
		Symbol: "paperclip",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M11.6 5.2L6.3 10.5a2 2 0 1 1-2.8-2.8l5.8-5.8a3.2 3.2 0 0 1 4.5 4.5l-5.8 5.8a4.4 4.4 0 0 1-6.2-6.2l5-5"/>` +
				`</svg>`,
		)),
	}
	AgentBoltOutlineIcon = IconRef{
		Symbol: "bolt",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M9.1 1.9L3.7 9h3.9l-.6 5.1L12.3 7H8.4l.7-5.1z"/>` +
				`</svg>`,
		)),
	}
	AgentStarOutlineIcon = IconRef{
		Symbol: "star",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M8 1.9l1.85 3.76 4.15.6-3 2.93.7 4.13L8 11.38l-3.7 1.94.7-4.13-3-2.93 4.15-.6L8 1.9z"/>` +
				`</svg>`,
		)),
	}
	AgentStarFilledIcon = IconRef{
		Symbol: "star.fill",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<path d="M8 1.7l1.95 3.95 4.35.63-3.15 3.07.74 4.34L8 11.64l-3.89 2.05.74-4.34L1.7 6.28l4.35-.63L8 1.7z"/>` +
				`</svg>`,
		)),
	}
	AgentPromptTraceIcon = IconRef{
		Symbol: "list.bullet.indent",
		Weight: sfsymbols.Regular,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.2h11M2.5 8h.01M5 8h8.5M2.5 11.8h.01M5 11.8h6.5"/>` +
				`</svg>`,
		)),
	}
	SidebarMachineIcon = IconRef{
		Symbol: "desktopcomputer",
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.5" y="2" width="13" height="9" rx="1.5"/><path d="M8 11v3m-3 0h6"/>` +
				`</svg>`,
		)),
	}
	AgentHistoryUpIcon = IconRef{
		Symbol: "arrow.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 12.75V3.4M4.1 7.2L8 3.3l3.9 3.9"/>` +
				`</svg>`,
		)),
	}
	AgentCompactIcon = IconRef{
		Symbol: "rectangle.compress.vertical",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 8h10M8 2.25v3.5M6 4l2 1.85L10 4M8 13.75v-3.5M6 12l2-1.85L10 12"/>` +
				`</svg>`,
		)),
	}
	SidebarFocusActiveIcon = MobilePulseIcon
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
