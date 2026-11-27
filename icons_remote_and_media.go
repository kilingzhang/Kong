package main

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

var (
	rdTouchIcon = iconRef{
		symbol: "hand.point.up.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.25 8.5V3.75a1.25 1.25 0 0 1 2.5 0V7.5M8.75 7.5a1.15 1.15 0 0 1 2.3 0v1M11.05 8.2a1.1 1.1 0 0 1 2.2 0v2.3a4 4 0 0 1-4 4H8a3.8 3.8 0 0 1-3.1-1.6l-1.6-2.3a1.15 1.15 0 0 1 1.75-1.45l1.2 1.1"/>` +
				`</svg>`,
		)),
	}
	rdRightClickIcon = iconRef{
		symbol: "cursorarrow.click.2",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="4" y="2" width="8" height="12" rx="4"/>` +
				`<path d="M8 2v4.75M4 6.75h8M10 3.75v1.5"/>` +
				`</svg>`,
		)),
	}
	rdZoomInIcon = iconRef{
		symbol: "plus.magnifyingglass",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="7" cy="7" r="4.5"/><path d="M10.4 10.4L13.75 13.75M7 5v4M5 7h4"/>` +
				`</svg>`,
		)),
	}
	rdZoomOutIcon = iconRef{
		symbol: "minus.magnifyingglass",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="7" cy="7" r="4.5"/><path d="M10.4 10.4L13.75 13.75M5 7h4"/>` +
				`</svg>`,
		)),
	}
	rdTargetIcon = iconRef{
		symbol: "display.2",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.75" width="9.5" height="7" rx="1.4"/><path d="M4.5 12.25h4M6.5 9.75v2.5M11.25 5.25h1.5A1.5 1.5 0 0 1 14.25 6.75v4.5a1.5 1.5 0 0 1-1.5 1.5H9.5"/>` +
				`</svg>`,
		)),
	}
	rdClipboardIcon = iconRef{
		symbol: "doc.on.clipboard",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="3" y="3" width="10" height="11.25" rx="1.75"/>` +
				`<path d="M6 3V2.25A.75.75 0 0 1 6.75 1.5h2.5a.75.75 0 0 1 .75.75V3M5.75 7.5h4.5M5.75 10.5h3"/>` +
				`</svg>`,
		)),
	}
	rdCommandIcon = iconRef{
		symbol: "command",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 6h4v4H6zM6 6V4.25a1.75 1.75 0 1 0-1.75 1.75H6zm4 0V4.25a1.75 1.75 0 1 1 1.75 1.75H10zm-4 4v1.75a1.75 1.75 0 1 1-1.75-1.75H6zm4 0v1.75a1.75 1.75 0 1 0 1.75-1.75H10z"/>` +
				`</svg>`,
		)),
	}
	rdFullScreenIcon = iconRef{
		symbol: "arrow.up.left.and.arrow.down.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.5 2.5h4v4M13.5 2.5L9.25 6.75M6.5 13.5h-4v-4M2.5 13.5l4.25-4.25"/>` +
				`</svg>`,
		)),
	}
	rdExitFullIcon = iconRef{
		symbol: "arrow.down.right.and.arrow.up.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 6.5h4v-4M6.5 6.5L2.25 2.25M13.5 9.5h-4v4M9.5 9.5l4.25 4.25"/>` +
				`</svg>`,
		)),
	}
	rdScaleActualIcon = iconRef{
		symbol: "arrow.up.backward.and.arrow.down.forward.square",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2" width="12" height="12" rx="2.25"/>` +
				`<path d="M5.25 5.25h2.5M5.25 5.25v2.5M10.75 10.75h-2.5M10.75 10.75v-2.5"/>` +
				`</svg>`,
		)),
	}
	rdScaleFitIcon = iconRef{
		symbol: "arrow.down.forward.and.arrow.up.backward.square",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2" width="12" height="12" rx="2.25"/>` +
				`<path d="M4.75 7.25h2.5v-2.5M11.25 8.75h-2.5v2.5"/>` +
				`</svg>`,
		)),
	}
	rdGaugeIcon = iconRef{
		symbol: "gauge.with.dots.needle.67percent",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.75 11.25a6 6 0 1 1 10.5 0"/><path d="M8 9.25l3-3"/><circle cx="8" cy="9.75" r="1"/>` +
				`</svg>`,
		)),
	}
	rdChevronUpIcon = iconRef{
		symbol: "chevron.compact.up",
		weight: sfsymbols.Semibold,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 10" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 7.5L12 2.5L21 7.5"/>` +
				`</svg>`,
		)),
	}
	rdChevronDownIcon = iconRef{
		symbol: "chevron.compact.down",
		weight: sfsymbols.Semibold,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 10" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 2.5L12 7.5L21 2.5"/>` +
				`</svg>`,
		)),
	}
	rdSlidersIcon = iconRef{
		symbol: "slider.horizontal.3",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.25h11M2.5 8h11M2.5 11.75h11"/><circle cx="5.5" cy="4.25" r="1.4" fill="currentColor"/><circle cx="10.5" cy="8" r="1.4" fill="currentColor"/><circle cx="7" cy="11.75" r="1.4" fill="currentColor"/>` +
				`</svg>`,
		)),
	}
	rdLockIcon = iconRef{
		symbol: "lock",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="3" y="7" width="10" height="7" rx="1.75"/><path d="M5.25 7V5a2.75 2.75 0 1 1 5.5 0v2"/>` +
				`</svg>`,
		)),
	}
	rdEyeIcon = iconRef{
		symbol: "eye",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.75 8s2.5-4.25 6.25-4.25S14.25 8 14.25 8s-2.5 4.25-6.25 4.25S1.75 8 1.75 8z"/><circle cx="8" cy="8" r="1.85"/>` +
				`</svg>`,
		)),
	}
	rdMoreIcon = iconRef{
		symbol: "ellipsis",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<circle cx="3.5" cy="8" r="1.35"/><circle cx="8" cy="8" r="1.35"/><circle cx="12.5" cy="8" r="1.35"/>` +
				`</svg>`,
		)),
	}
	rdPointerLockIcon = iconRef{
		symbol: "computermouse",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="4" y="1.75" width="8" height="12.5" rx="4"/>` +
				`<path d="M8 4.25v2.5"/>` +
				`</svg>`,
		)),
	}
	rdAudioOnIcon = iconRef{
		symbol: "speaker.wave.2",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 6.25h2.5l3.25-2.75v9L5 9.75H2.5a.75.75 0 0 1-.75-.75V7a.75.75 0 0 1 .75-.75z"/>` +
				`<path d="M10.75 5.75a3.2 3.2 0 0 1 0 4.5M12.75 4a5.6 5.6 0 0 1 0 8"/>` +
				`</svg>`,
		)),
	}
	rdAudioOffIcon = iconRef{
		symbol: "speaker.slash",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 6.25h2.5l3.25-2.75v9L5 9.75H2.5a.75.75 0 0 1-.75-.75V7a.75.75 0 0 1 .75-.75z"/>` +
				`<path d="M10.75 6l3.5 4M14.25 6l-3.5 4"/>` +
				`</svg>`,
		)),
	}
	rdHDRIcon = iconRef{
		symbol: "sun.max",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<circle cx="8" cy="8" r="3"/>` +
				`<path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.6 3.6l1.05 1.05M11.35 11.35l1.05 1.05M12.4 3.6l-1.05 1.05M4.65 11.35L3.6 12.4"/>` +
				`</svg>`,
		)),
	}
	rdResolutionIcon = iconRef{
		symbol: "aspectratio",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="3" width="12.5" height="10" rx="1.75"/>` +
				`<path d="M4.25 7.5V5.25H6.5M11.75 8.5v2.25H9.5"/>` +
				`</svg>`,
		)),
	}
	rdDropFileIcon = iconRef{
		symbol: "arrow.up.doc",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.25 2h5l3 3v8.25A1.25 1.25 0 0 1 11 14.5H5a1.25 1.25 0 0 1-1.25-1.25V3.25A1.25 1.25 0 0 1 4.25 2z"/>` +
				`<path d="M8 11.5v-4M6.25 9.25L8 7.5l1.75 1.75"/>` +
				`</svg>`,
		)),
	}
	rdQuickInputIcon = iconRef{
		symbol: "text.insert",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 4h11M2.5 8h7M2.5 12h5M11.5 9.5v4M9.5 11.5h4"/>` +
				`</svg>`,
		)),
	}
	rdIMEIcon = iconRef{
		symbol: "globe",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.75"/><ellipse cx="8" cy="8" rx="2.55" ry="5.75"/><path d="M2.45 8h11.1"/>` +
				`</svg>`,
		)),
	}
	rdChroma444Icon = iconRef{
		symbol: "sparkles",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2l1.4 3.6L13 7l-3.6 1.4L8 12l-1.4-3.6L3 7l3.6-1.4L8 2z"/>` +
				`<path d="M12.75 11.25l.5 1.25 1.25.5-1.25.5-.5 1.25-.5-1.25-1.25-.5 1.25-.5.5-1.25z"/>` +
				`</svg>`,
		)),
	}
	rdVirtualDisplayIcon = iconRef{
		symbol: "rectangle.badge.plus",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.75" width="12.5" height="8.5" rx="1.75"/>` +
				`<path d="M5.5 13.75h5M8 11.25v2.5M6 7h4M8 5v4"/>` +
				`</svg>`,
		)),
	}
	rdPiPIcon = iconRef{
		symbol: "pip.enter",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.75"/>` +
				`<rect x="7.75" y="7.5" width="4.75" height="3.75" rx="0.9" fill="currentColor" fill-opacity="0.22"/>` +
				`</svg>`,
		)),
	}
	rdCameraIcon = iconRef{
		symbol: "camera",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.25 5.25h2l1.1-1.75h5.3l1.1 1.75h2a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1h-11.5a1 1 0 0 1-1-1v-6a1 1 0 0 1 1-1z"/>` +
				`<circle cx="8" cy="9" r="2.3"/>` +
				`</svg>`,
		)),
	}
	wsCloudUploadIcon = iconRef{
		symbol: "icloud.and.arrow.up",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.6 12.2H4a2.75 2.75 0 0 1-.35-5.48A3.8 3.8 0 0 1 11.1 6a2.6 2.6 0 0 1 .9 5.05"/>` +
				`<path d="M8 13.5V8.2M6 10.1l2-2 2 2"/>` +
				`</svg>`,
		)),
	}
	wsCommitIcon = iconRef{
		symbol: "circle.circle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="2.75"/>` +
				`<path d="M1.75 8h3.5M10.75 8h3.5"/>` +
				`</svg>`,
		)),
	}
	wsPullRequestIcon = iconRef{
		symbol: "arrow.triangle.pull",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="4.5" cy="3.75" r="1.5"/><circle cx="4.5" cy="12.25" r="1.5"/><circle cx="11.5" cy="12.25" r="1.5"/>` +
				`<path d="M4.5 5.25v5.5M8.5 3.75h1.5a1.5 1.5 0 0 1 1.5 1.5v5.5M9.75 2.5L8.25 3.75l1.5 1.25"/>` +
				`</svg>`,
		)),
	}
	wsChevronDownIcon = iconRef{
		symbol: "chevron.down",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 5.75 8 10.25l4.5-4.5"/>` +
				`</svg>`,
		)),
	}
	wsChevronRightIcon = iconRef{
		symbol: "chevron.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 3.5 10.25 8l-4.5 4.5"/>` +
				`</svg>`,
		)),
	}
	wsEditIcon = iconRef{
		symbol: "pencil",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="m3 13 3.4-.8L13 5.6a1.4 1.4 0 0 0 0-2l-.6-.6a1.4 1.4 0 0 0-2 0L3.8 9.6 3 13zm6.2-8.8 2.6 2.6"/>` +
				`</svg>`,
		)),
	}
	wsTrashIcon = iconRef{
		symbol: "trash",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.75 4.25h10.5M6 4.25V2.75a.75.75 0 0 1 .75-.75h2.5a.75.75 0 0 1 .75.75v1.5"/>` +
				`<path d="M4 4.25l.65 8.1a1.25 1.25 0 0 0 1.25 1.15h4.2a1.25 1.25 0 0 0 1.25-1.15l.65-8.1"/>` +
				`</svg>`,
		)),
	}
	wsPlayOutlineIcon = iconRef{
		symbol: "play",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M4.5 3.1 12.75 8 4.5 12.9V3.1z"/>` +
				`</svg>`,
		)),
	}

	// Right Panel & Surface Launcher icons (T3 Code 16x16 optical balance).
	rpMaximizeIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M9.75 2.25h4v4M13.5 2.5L9.1 6.9M6.25 13.75h-4v-4M2.5 13.5l4.4-4.4"/>` +
				`</svg>`,
		)),
	}
	rpMinimizeIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M13.5 6.25h-3.75V2.5M9.9 6.1L14 2M2.5 9.75h3.75v3.75M6.1 9.9L2 14"/>` +
				`</svg>`,
		)),
	}
	rpBrowserIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="6"/>` +
				`<path d="M2.2 8h11.6M8 2a9.8 9.8 0 0 1 2.4 6A9.8 9.8 0 0 1 8 14a9.8 9.8 0 0 1-2.4-6A9.8 9.8 0 0 1 8 2z"/>` +
				`</svg>`,
		)),
	}
	rpTerminalIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.5" width="12" height="11" rx="2"/>` +
				`<path d="m5 6.2 2 1.8-2 1.8M8.5 10h2.5"/>` +
				`</svg>`,
		)),
	}
	rpFilesIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.5 2.25h5l3 3V12a1.5 1.5 0 0 1-1.5 1.5h-6.5A1.5 1.5 0 0 1 4 12V3.75a1.5 1.5 0 0 1 1.5-1.5z"/>` +
				`<path d="M10.25 2.25v3.25h3.25M2.25 5.5V13A1.75 1.75 0 0 0 4 14.75h6.5"/>` +
				`</svg>`,
		)),
	}
	rpDiffIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.25 2h5.25l3 3v8.25A1.25 1.25 0 0 1 11.25 14.5h-7A1.25 1.25 0 0 1 3 13.25V3.25A1.25 1.25 0 0 1 4.25 2z"/>` +
				`<path d="M7.75 6v3M6.25 7.5h3M6.25 11.25h3"/>` +
				`</svg>`,
		)),
	}
	rpLinkedPRIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6.8 9.2a2.5 2.5 0 0 0 3.5 0l2-2a2.5 2.5 0 0 0-3.5-3.5L7.7 4.8"/>` +
				`<path d="M9.2 6.8a2.5 2.5 0 0 0-3.5 0l-2 2a2.5 2.5 0 0 0 3.5 3.5l1.1-1.1"/>` +
				`</svg>`,
		)),
	}
	rpDeviceIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="4.25" y="1.75" width="7.5" height="12.5" rx="1.75"/>` +
				`<path d="M7.25 11.75h1.5"/>` +
				`</svg>`,
		)),
	}
	devHomeIcon = iconRef{
		symbol: "house",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.25 7.5 8 2.5l5.75 5"/><path d="M3.75 6.5v6.25a1 1 0 0 0 1 1h6.5a1 1 0 0 0 1-1V6.5"/>` +
				`</svg>`,
		)),
	}
	devRotateIcon = iconRef{
		symbol: "rotate.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.1 6.2A5.25 5.25 0 1 1 4 11.7"/><path d="M2.75 3.25v3.25H6"/>` +
				`</svg>`,
		)),
	}
	devPowerIcon = iconRef{
		symbol: "power",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M8 2.25v5.25"/><path d="M4.6 4.5a5 5 0 1 0 6.8 0"/>` +
				`</svg>`,
		)),
	}
	devMoonIcon = iconRef{
		symbol: "moon",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.75 9.8A5.25 5.25 0 0 1 6.2 3.25a5.5 5.5 0 1 0 6.55 6.55z"/>` +
				`</svg>`,
		)),
	}
	devCube3DIcon = iconRef{
		symbol: "cube",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 1.8 13.4 4.9v6.2L8 14.2 2.6 11.1V4.9L8 1.8z"/><path d="M8 8.1 13.4 4.9M8 8.1 2.6 4.9M8 8.1v6.1"/>` +
				`</svg>`,
		)),
	}
	devTextSizeIcon = iconRef{
		symbol: "textformat.size",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 4h10M8 4v9M5.75 13h4.5"/>` +
				`</svg>`,
		)),
	}
	devRecentsIcon = iconRef{
		symbol: "square",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<rect x="3.25" y="3.25" width="9.5" height="9.5" rx="2"/>` +
				`</svg>`,
		)),
	}
	rpSideChatIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.5 1.5 0 0 1 4 2.25h6A1.5 1.5 0 0 1 11.5 3.75v4A1.5 1.5 0 0 1 10 9.25H6l-2.5 2v-2H4A1.5 1.5 0 0 1 2.5 7.75z"/>` +
				`<path d="M11.5 6.25h.75A1.5 1.5 0 0 1 13.75 7.75v3.5a1.5 1.5 0 0 1-1.5 1.5h-.5v1.75L9.5 12.75H7.25A1.5 1.5 0 0 1 5.75 11.25"/>` +
				`</svg>`,
		)),
	}

	// Project script 6-icon palette (play, test, lint, configure, build, debug).
	scriptPlayIcon = iconRef{
		symbol: "play",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<path d="M4.5 3.1 12.75 8 4.5 12.9V3.1z"/>` +
				`</svg>`,
		)),
	}
	scriptTestIcon = iconRef{
		symbol: "flask",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M6 2.5h4M6.75 2.5v3.6L3.25 12a1 1 0 0 0 .85 1.5h7.8a1 1 0 0 0 .85-1.5L9.25 6.1V2.5"/>` +
				`</svg>`,
		)),
	}
	scriptLintIcon = iconRef{
		symbol: "checklist",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="m2.5 5 1.5 1.5 2.5-2.75M8 5h5.5M2.5 11l1.5 1.5 2.5-2.75M8 11h5.5"/>` +
				`</svg>`,
		)),
	}
	scriptConfigIcon = iconRef{
		symbol: "wrench.and.screwdriver",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M10.7 2.4a2.7 2.7 0 0 0-3.3 3.3L3.1 10a1.3 1.3 0 1 0 1.85 1.85l4.3-4.3a2.7 2.7 0 0 0 3.3-3.3l-1.35 1.35-1.6-.2-.2-1.6 1.3-1.4z"/>` +
				`</svg>`,
		)),
	}
	scriptBuildIcon = iconRef{
		symbol: "hammer",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="m9.5 3.5 3 3-1.6 1.6-3-3 1.6-1.6zM8.7 5.9 2.75 11.85a1 1 0 1 0 1.4 1.4L10.1 7.3"/>` +
				`</svg>`,
		)),
	}
	scriptDebugIcon = iconRef{
		symbol: "ladybug",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<rect x="4.5" y="4.5" width="7" height="8" rx="3.5"/><path d="M6.25 4.75a1.75 1.75 0 0 1 3.5 0M8 6.5v6M2.25 8h2.25M11.5 8h2.25M2.75 5.25l1.9 1M13.25 5.25l-1.9 1M2.75 11.5l1.9-1M13.25 11.5l-1.9-1"/>` +
				`</svg>`,
		)),
	}

	tdSlidersIcon = iconRef{
		symbol: "slider.horizontal.3",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round">` +
				`<path d="M2.5 4.25h11M2.5 8h11M2.5 11.75h11"/><circle cx="5.5" cy="4.25" r="1.4" fill="currentColor"/><circle cx="10.5" cy="8" r="1.4" fill="currentColor"/><circle cx="7" cy="11.75" r="1.4" fill="currentColor"/>` +
				`</svg>`,
		)),
	}
	tdAutomateIcon = iconRef{
		symbol: "clock.arrow.2.circlepath",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.9 6.5A5.2 5.2 0 1 0 12.3 11"/><path d="M13.4 3.5v3.2h-3.2M8 5.25v3l2 1.15"/>` +
				`</svg>`,
		)),
	}
	tdSparklesIcon = iconRef{
		symbol: "sparkles",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M8 2l1.4 3.6L13 7l-3.6 1.4L8 12l-1.4-3.6L3 7l3.6-1.4L8 2z"/><path d="M12.75 11.25l.5 1.25 1.25.5-1.25.5-.5 1.25-.5-1.25-1.25-.5 1.25-.5.5-1.25z"/>` +
				`</svg>`,
		)),
	}
	tdStopIcon = iconRef{
		symbol: "stop.fill",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="3.25" y="3.25" width="9.5" height="9.5" rx="2"/>` +
				`</svg>`,
		)),
	}
	profileDisclosureClosedIcon = iconRef{
		symbol: "chevron.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 3.5 10.25 8l-4.5 4.5"/>` +
				`</svg>`,
		)),
	}
	profileDisclosureOpenIcon = iconRef{
		symbol: "chevron.down",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 5.75 8 10.25l4.5-4.5"/>` +
				`</svg>`,
		)),
	}

	// Pre-send image editor toolbar icons.
	imgEditBrushIcon = iconRef{
		symbol: "pencil.tip",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M11.6 2.4a1.5 1.5 0 0 1 2.1 2.1l-7.5 7.5-3.2.9.9-3.2 7.7-7.3z"/>` +
				`<path d="M9.8 4.2l2 2"/>` +
				`</svg>`,
		)),
	}
	imgEditRectIcon = iconRef{
		symbol: "rectangle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="3.25" width="11.5" height="9.5" rx="1.5"/>` +
				`</svg>`,
		)),
	}
	imgEditArrowIcon = iconRef{
		symbol: "arrow.up.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.25 12.75L12.5 3.5"/>` +
				`<path d="M6.75 3.5H12.5V9.25"/>` +
				`</svg>`,
		)),
	}
	imgEditTextIcon = iconRef{
		symbol: "textformat",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 3.5h10M8 3.5v9.25M5.75 12.75h4.5"/>` +
				`</svg>`,
		)),
	}
	imgEditMosaicIcon = iconRef{
		symbol: "checkerboard.rectangle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="currentColor">` +
				`<rect x="2.25" y="2.25" width="3.5" height="3.5" rx="0.5"/>` +
				`<rect x="9.25" y="2.25" width="3.5" height="3.5" rx="0.5"/>` +
				`<rect x="5.75" y="5.75" width="3.5" height="3.5" rx="0.5"/>` +
				`<rect x="2.25" y="9.25" width="3.5" height="3.5" rx="0.5"/>` +
				`<rect x="9.25" y="9.25" width="3.5" height="3.5" rx="0.5"/>` +
				`</svg>`,
		)),
	}
	imgEditCropIcon = iconRef{
		symbol: "crop",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.75 2v9.25H14"/>` +
				`<path d="M2 4.75h9.25V14"/>` +
				`</svg>`,
		)),
	}
	imgEditRotateIcon = iconRef{
		symbol: "rotate.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.5 5.25A5 5 0 1 0 13 8.5"/>` +
				`<path d="M12.75 2.5v3h-3"/>` +
				`</svg>`,
		)),
	}
	imgEditUndoIcon = iconRef{
		symbol: "arrow.uturn.backward",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 4.25L2.5 7.25l3.25 3"/>` +
				`<path d="M3 7.25h6.5a3.5 3.5 0 0 1 0 7H7.25"/>` +
				`</svg>`,
		)),
	}
	imgEditRedoIcon = iconRef{
		symbol: "arrow.uturn.forward",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M10.25 4.25l3.25 3-3.25 3"/>` +
				`<path d="M13 7.25H6.5a3.5 3.5 0 0 0 0 7h2.25"/>` +
				`</svg>`,
		)),
	}
	imgEditResetIcon = iconRef{
		symbol: "arrow.counterclockwise",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.5 5.25A5 5 0 1 1 3 8.5"/>` +
				`<path d="M3.25 2.5v3h3"/>` +
				`</svg>`,
		)),
	}
	imgEditTextBgIcon = iconRef{
		symbol: "character.textbox",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="3" width="12" height="10" rx="2"/>` +
				`<path d="M5.25 6h5.5M8 6v4.5"/>` +
				`</svg>`,
		)),
	}
	imgEditStepIcon = iconRef{
		symbol: "1.circle",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="8" cy="8" r="5.75"/>` +
				`<path d="M7.1 6.1L8.4 5v6M7.1 11h2.5"/>` +
				`</svg>`,
		)),
	}
	imgEditCalloutIcon = iconRef{
		symbol: "text.bubble",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.75 1.75 0 0 1 4.25 2h7.5A1.75 1.75 0 0 1 13.5 3.75v5.5A1.75 1.75 0 0 1 11.75 11H7.2l-2.7 2.5V11h-.25A1.75 1.75 0 0 1 2.5 9.25z"/>` +
				`<path d="M5.25 5.5h5.5M5.25 8h3.75"/>` +
				`</svg>`,
		)),
	}
)

var (
	citationQuoteSVG = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="M6.4 4.5C4.1 5.2 3.1 7 3.1 9.1v2.4h4V7.7H3.3m9.1-3.2C10.1 5.2 9.1 7 9.1 9.1v2.4h4V7.7H9.3"/>` +
			`</svg>`,
	))
	citationEditSVG = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="m3 13 3.4-.8L13 5.6a1.4 1.4 0 0 0 0-2l-.6-.6a1.4 1.4 0 0 0-2 0L3.8 9.6 3 13zm6.2-8.8 2.6 2.6"/>` +
			`</svg>`,
	))
)
