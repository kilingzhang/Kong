package kit

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

var (
	//archlint:keep Phase 0 contract for parallel worktree callers; remove in Phase 2
	MobilePulseIcon = IconRef{
		Symbol: "waveform.path.ecg",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.5 8.5h2.7l1.6-4.4 2.4 7.8 2.1-5.4 1.3 2h2.9"/>` +
				`</svg>`,
		)),
	}
	//archlint:keep Phase 0 contract for parallel worktree callers; remove in Phase 2
	MobileSessionsIcon = IconRef{
		Symbol: "bubble.left.and.bubble.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.5h7.2a1.3 1.3 0 0 1 1.3 1.3v3.9a1.3 1.3 0 0 1-1.3 1.3H5.5l-2.4 2v-2H2.5a1.3 1.3 0 0 1-1.3-1.3V4.8a1.3 1.3 0 0 1 1.3-1.3z"/>` +
				`<path d="M11 6.2h2.2a1.3 1.3 0 0 1 1.3 1.3v3.3a1.3 1.3 0 0 1-1.3 1.3h-.5v1.6l-1.9-1.6H7.8"/>` +
				`</svg>`,
		)),
	}
	//archlint:keep Phase 0 contract for parallel worktree callers; remove in Phase 2
	MobileNodesIcon = IconRef{
		Symbol: "desktopcomputer",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.8" y="2.6" width="12.4" height="8.4" rx="1.5"/>` +
				`<path d="M6.2 11v2.4M9.8 11v2.4M4.6 13.4h6.8"/>` +
				`</svg>`,
		)),
	}
	//archlint:keep Phase 0 contract for parallel worktree callers; remove in Phase 2
	MobileGridOverviewIcon = IconRef{
		Symbol: "square.grid.2x2",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.2" y="2.2" width="4.8" height="4.8" rx="1"/>` +
				`<rect x="9" y="2.2" width="4.8" height="4.8" rx="1"/>` +
				`<rect x="2.2" y="9" width="4.8" height="4.8" rx="1"/>` +
				`<rect x="9" y="9" width="4.8" height="4.8" rx="1"/>` +
				`</svg>`,
		)),
	}
	//archlint:keep Phase 0 contract for parallel worktree callers; remove in Phase 2
	MobileCameraSnapIcon = IconRef{
		Symbol: "camera.viewfinder",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.2 5V3.4A1.2 1.2 0 0 1 3.4 2.2H5M11 2.2h1.6a1.2 1.2 0 0 1 1.2 1.2V5M13.8 11v1.6a1.2 1.2 0 0 1-1.2 1.2H11M5 13.8H3.4a1.2 1.2 0 0 1-1.2-1.2V11"/>` +
				`<circle cx="8" cy="8" r="2.3"/>` +
				`</svg>`,
		)),
	}
	//archlint:keep Phase 0 contract for parallel worktree callers; remove in Phase 2
	MobileSplitVerticalIcon = IconRef{
		Symbol: "rectangle.split.1x2",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.2" y="2.2" width="11.6" height="11.6" rx="1.6"/>` +
				`<path d="M2.2 8h11.6"/>` +
				`</svg>`,
		)),
	}
)
