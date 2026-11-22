package main

import (
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
)

type openInAppOption struct {
	ID      string
	Name    string
	AppPath string
	Icon    iconRef
}

var (
	openInFinderIcon   = iconRef{symbol: "folder", weight: sfsymbols.Medium}
	openInEditorIcon   = iconRef{symbol: "chevron.left.forwardslash.chevron.right", weight: sfsymbols.Medium}
	openInTerminalIcon = iconRef{symbol: "terminal", weight: sfsymbols.Medium}
)

func (a *app) resolvedOpenInApps() []openInAppOption {
	return installedOpenInApps()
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
	if a != nil && a.openInAppHook != nil {
		return a.openInAppHook(appID, dirPath)
	}
	return openPathInExternalApp(appID, dirPath)
}
