package main

import (
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/openapp"
	"kong/internal/ui/kit"
)

type openInAppOption struct {
	ID      string
	Name    string
	AppPath string
	Icon    kit.IconRef
}

var (
	openInFinderIcon = kit.IconRef{
		Symbol: "folder",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2 4.25A1.5 1.5 0 0 1 3.5 2.75h2.9l1.35 1.5h4.75a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.75z"/>` +
				`</svg>`,
		)),
	}
	openInEditorIcon = kit.IconRef{
		Symbol: "chevron.left.forwardslash.chevron.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.2 4.5 2.1 8l3.1 3.5M10.8 4.5 13.9 8l-3.1 3.5M9.1 3.2 6.9 12.8"/>` +
				`</svg>`,
		)),
	}
	openInTerminalIcon = kit.IconRef{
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

func openInAppIcon(kind openapp.IconKind) kit.IconRef {
	switch kind {
	case openapp.IconCursor:
		return kit.CursorBrandIcon
	case openapp.IconAntigravity:
		return kit.AntigravityBrandIcon
	case openapp.IconTerminal:
		return kit.TerminalIcon
	case openapp.IconEditor:
		return openInEditorIcon
	default:
		return openInFinderIcon
	}
}

func (a *app) resolvedOpenInApps() []openInAppOption {
	raw := openapp.Installed()
	out := make([]openInAppOption, len(raw))
	for i, item := range raw {
		out[i] = openInAppOption{
			ID:      item.ID,
			Name:    item.Name,
			AppPath: item.AppPath,
			Icon:    openInAppIcon(item.IconKind),
		}
	}
	return out
}

func (a *app) selectedOpenInApp() openInAppOption {
	apps := a.resolvedOpenInApps()
	if len(apps) == 0 {
		return openInAppOption{ID: "finder", Name: "Finder", Icon: openInFinderIcon}
	}
	want := strings.ToLower(strings.TrimSpace(a.prefs.Interface.DefaultOpenInApp))
	for _, opt := range apps {
		if opt.ID == want {
			return opt
		}
	}
	return apps[0]
}

func (a *app) launchOpenInApp(appID, dirPath string) error {
	if a != nil && a.paneMaps.openInAppHook != nil {
		return a.paneMaps.openInAppHook(appID, dirPath)
	}
	return openapp.OpenPath(appID, dirPath)
}
