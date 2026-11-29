package main

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
)

var extensionSidebarGlyphs = map[string]iconRef{
	"artideck": {svg: uiSVG("artideck-mark.svg")},
	"ryugi":    {svg: uiSVG("artideck-mark.svg")},
}

func extensionSidebarIcon(name string) iconRef {
	if icon, ok := extensionSidebarGlyphs[name]; ok {
		return icon
	}
	if name == "" {
		return agentMcpIcon
	}
	return iconRef{symbol: name, weight: sfsymbols.Medium, svg: agentMcpIcon.svg}
}

type extensionSidebarAction struct {
	pluginID string
	action   kongrpc.ExtensionSidebarAction
}

func (a *app) renderExtensionSidebarActions(c *ui.Context, t *ui.Theme, p uiPalette, size, radius, gap float32, disableMotion bool) {
	var actions []extensionSidebarAction
	for _, ext := range a.subsystems.extUI.extensions {
		if !ext.Record.Enabled || ext.Manifest == nil || ext.Manifest.UI == nil {
			continue
		}
		for _, action := range ext.Manifest.UI.SidebarActions {
			actions = append(actions, extensionSidebarAction{pluginID: ext.Record.ID, action: action})
		}
	}
	if len(actions) == 0 {
		return
	}
	width := float32(len(actions))*(size+gap) - gap
	// Only the plugin strip takes overflow. Keep the built-in actions available
	// as more extensions add buttons or the sidebar becomes narrower.
	ui.ScrollHorizontal(c.Key("sidebar-extension-actions")).Size(width, size).MinWidth(0).Gap(gap).
		ScrollbarAxes(true, false).
		ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 4, ThumbWidth: 2, MinLength: 20}).
		Children(func() {
			for _, entry := range actions {
				action := entry.action
				btn := ui.ButtonBase(c.Key("sidebar-extension-action-"+entry.pluginID+":"+action.ID)).
					Size(size, size).Shrink(0).Radius(radius).Center().Label(action.Label).Tooltip(action.Label)
				hovered, pressed := touchHover(c, btn), btn.Pressed()
				if pressed {
					btn.Background(p.Pressed)
				} else if hovered {
					btn.Background(p.Hover)
				}
				applyTouchPressScale(c, btn, 0.92, disableMotion)
				btn.Children(func() {
					extensionSidebarIcon(action.Icon).standardView(c, a.sidebarChromeIconTone(t, p, hovered || pressed))
				})
				btn.OnClick(func() {
					a.touchHapticSelection(c)
					a.compactNavA.compactSidebarOpen = false
					a.openExtensionActionWindow(entry.pluginID, action)
				})
			}
		})
}
