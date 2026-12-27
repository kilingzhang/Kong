package kit

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

// WorkflowIcon stands for Workflow everywhere: two pieces of work that lead
// to each other and back.
var WorkflowIcon = IconRef{
	Symbol: "point.topleft.down.to.point.bottomright.curvepath",
	Weight: sfsymbols.Medium,
	SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
			`<rect x="1.9" y="1.9" width="5" height="5" rx="1.4"/><rect x="9.1" y="9.1" width="5" height="5" rx="1.4"/>` +
			`<path d="M9.2 4.4h1.4a1 1 0 0 1 1 1v1.4M6.8 11.6H5.4a1 1 0 0 1-1-1V9.2"/>` +
			`</svg>`,
	)),
}
