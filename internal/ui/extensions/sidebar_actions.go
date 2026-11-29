package extensions

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

var sidebarGlyphs = map[string]kit.IconRef{
	"artideck": {SVG: kit.SVG("artideck-mark.svg")},
	"ryugi":    {SVG: kit.SVG("artideck-mark.svg")},
}

func sidebarIcon(name string) kit.IconRef {
	if icon, ok := sidebarGlyphs[name]; ok {
		return icon
	}
	if name == "" {
		return kit.ExtensionIcon
	}
	return kit.IconRef{Symbol: name, Weight: sfsymbols.Medium, SVG: kit.ExtensionIcon.SVG}
}

// SidebarActionEntry pairs a plugin ID with one registered sidebar action.
type SidebarActionEntry struct {
	PluginID string
	Action   kongrpc.ExtensionSidebarAction
}

// RenderSidebarActions renders the horizontally scrollable strip of enabled extension footer actions.
func (c *Controller) RenderSidebarActions(uc *ui.Context, t *ui.Theme, p kit.Palette, size, radius, gap float32, disableMotion bool) {
	var actions []SidebarActionEntry
	for _, ext := range c.extensions {
		if !ext.Record.Enabled || ext.Manifest == nil || ext.Manifest.UI == nil {
			continue
		}
		for _, action := range ext.Manifest.UI.SidebarActions {
			actions = append(actions, SidebarActionEntry{PluginID: ext.Record.ID, Action: action})
		}
	}
	if len(actions) == 0 {
		return
	}
	width := float32(len(actions))*(size+gap) - gap
	// Only the plugin strip takes overflow. Keep the built-in actions available
	// as more extensions add buttons or the sidebar becomes narrower.
	ui.ScrollHorizontal(uc.Key("sidebar-extension-actions")).Size(width, size).MinWidth(0).Gap(gap).
		ScrollbarAxes(true, false).
		ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 4, ThumbWidth: 2, MinLength: 20}).
		Children(func() {
			for _, entry := range actions {
				action := entry.Action
				btn := ui.ButtonBase(uc.Key("sidebar-extension-action-"+entry.PluginID+":"+action.ID)).
					Size(size, size).Shrink(0).Radius(radius).Center().Label(action.Label).Tooltip(action.Label)
				hovered, pressed := kit.TouchHover(uc, btn), btn.Pressed()
				if pressed {
					btn.Background(p.Pressed)
				} else if hovered {
					btn.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(uc, btn, 0.92, disableMotion)
				btn.Children(func() {
					sidebarIcon(action.Icon).StandardView(uc, c.host.SidebarChromeIconTone(t, p, hovered || pressed))
				})
				btn.OnClick(func() {
					c.host.TouchHapticSelection(uc)
					c.host.DismissCompactSidebar()
					c.OpenActionWindow(entry.PluginID, action)
				})
			}
		})
}
