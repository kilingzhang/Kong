package shell

import (
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/openapp"
	"kong/internal/ui/kit"
)

// OpenInAppOption describes an external app or Finder target for opening a workspace folder.
type OpenInAppOption struct {
	ID      string
	Name    string
	AppPath string
	Icon    kit.IconRef
}

var (
	// OpenInFinderIcon renders the folder glyph used for Finder open targets.
	OpenInFinderIcon = kit.IconRef{
		Symbol: "folder",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2 4.25A1.5 1.5 0 0 1 3.5 2.75h2.9l1.35 1.5h4.75a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.75z"/>` +
				`</svg>`,
		)),
	}
	// OpenInEditorIcon renders the code glyph used for generic editor open targets.
	OpenInEditorIcon = kit.IconRef{
		Symbol: "chevron.left.forwardslash.chevron.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.2 4.5 2.1 8l3.1 3.5M10.8 4.5 13.9 8l-3.1 3.5M9.1 3.2 6.9 12.8"/>` +
				`</svg>`,
		)),
	}
	// OpenInTerminalIcon renders the terminal glyph used for shell open targets.
	OpenInTerminalIcon = kit.IconRef{
		Symbol: "terminal",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="2"/>` +
				`<path d="m4.75 6.25 2 1.75-2 1.75M8.25 9.75h3"/>` +
				`</svg>`,
		)),
	}
)

// OpenInAppIcon maps an openapp.IconKind to its bundled kit.IconRef.
func OpenInAppIcon(kind openapp.IconKind) kit.IconRef {
	switch kind {
	case openapp.IconCursor:
		return kit.CursorBrandIcon
	case openapp.IconAntigravity:
		return kit.AntigravityBrandIcon
	case openapp.IconTerminal:
		return kit.TerminalIcon
	case openapp.IconEditor:
		return OpenInEditorIcon
	default:
		return OpenInFinderIcon
	}
}

// ResolvedOpenInApps lists installed local apps available for opening project roots.
func (ctrl *Controller) ResolvedOpenInApps() []OpenInAppOption {
	raw := openapp.Installed()
	out := make([]OpenInAppOption, len(raw))
	for i, item := range raw {
		out[i] = OpenInAppOption{
			ID:      item.ID,
			Name:    item.Name,
			AppPath: item.AppPath,
			Icon:    OpenInAppIcon(item.IconKind),
		}
	}
	return out
}

// SelectedOpenInApp returns the preferred default app or Finder fallback.
func (ctrl *Controller) SelectedOpenInApp() OpenInAppOption {
	apps := ctrl.ResolvedOpenInApps()
	if len(apps) == 0 {
		return OpenInAppOption{ID: "finder", Name: "Finder", Icon: OpenInFinderIcon}
	}
	want := ""
	if ctrl != nil && ctrl.host != nil {
		want = strings.ToLower(strings.TrimSpace(ctrl.host.DefaultOpenInApp()))
	}
	for _, opt := range apps {
		if opt.ID == want {
			return opt
		}
	}
	return apps[0]
}

// LaunchOpenInApp opens dirPath in appID (or invokes OpenInAppHook in tests).
func (ctrl *Controller) LaunchOpenInApp(appID, dirPath string) error {
	if ctrl != nil && ctrl.OpenInAppHook != nil {
		return ctrl.OpenInAppHook(appID, dirPath)
	}
	return openapp.OpenPath(appID, dirPath)
}
