package extensions

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

var sidebarGlyphs = map[string]kit.IconRef{
	"artideck": {SVG: kit.SVG("artideck-mark.svg")},
	"ryugi":    {SVG: kit.SVG("artideck-mark.svg")},
}

// SidebarActionIcon resolves the icon for a registered extension sidebar action.
func SidebarActionIcon(name string) kit.IconRef {
	if icon, ok := sidebarGlyphs[name]; ok {
		return icon
	}
	if name == "" {
		return kit.ExtensionIcon
	}
	return kit.IconRef{Symbol: name, Weight: sfsymbols.Medium, SVG: kit.ExtensionIcon.SVG}
}

// SurfaceIcon returns the extension-specific tab icon for page when applicable.
func SurfaceIcon(page *PageSurface) (kit.IconRef, bool) {
	if page == nil {
		return kit.IconRef{}, false
	}
	if page.SidebarAction != nil {
		return SidebarActionIcon(page.SidebarAction.Icon), true
	}
	if page.ExtensionPreview != nil && agentproto.IsArtideckPluginID(page.ExtensionPreview.Card.PluginID) {
		return SidebarActionIcon("artideck"), true
	}
	return kit.IconRef{}, false
}

// SidebarActionEntry pairs a plugin ID with one registered sidebar action.
type SidebarActionEntry struct {
	PluginID string
	Action   kongrpc.ExtensionSidebarAction
}

func enabledSidebarActionsFrom(installed []kongrpc.ExtensionStatusInfo) []SidebarActionEntry {
	var actions []SidebarActionEntry
	for _, ext := range installed {
		if !ext.Record.Enabled || ext.Manifest == nil || ext.Manifest.UI == nil {
			continue
		}
		for _, action := range ext.Manifest.UI.SidebarActions {
			actions = append(actions, SidebarActionEntry{PluginID: ext.Record.ID, Action: action})
		}
	}
	return actions
}

// EnabledSidebarActions returns all registered sidebar actions for currently enabled extensions.
func (c *Controller) EnabledSidebarActions() []SidebarActionEntry {
	return enabledSidebarActionsFrom(c.extensions)
}

// EnabledSidebarActionsForServer returns registered sidebar actions for enabled extensions on serverID.
func (c *Controller) EnabledSidebarActionsForServer(serverID string) []SidebarActionEntry {
	sid := kit.NormalizeServerID(serverID)
	if sid == kit.LocalServerID {
		return c.EnabledSidebarActions()
	}
	installed, _ := c.host.ExtensionCatalogForServer(sid)
	return enabledSidebarActionsFrom(installed)
}

// RenderSidebarActions renders the horizontally scrollable strip of enabled extension footer actions.
func (c *Controller) RenderSidebarActions(uc *ui.Context, t *ui.Theme, p kit.Palette, size, radius, gap float32, disableMotion bool) {
	actions := c.EnabledSidebarActions()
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
					SidebarActionIcon(action.Icon).StandardView(uc, c.host.SidebarChromeIconTone(t, p, hovered || pressed))
				})
				btn.OnClick(func() {
					c.host.TouchHapticSelection(uc)
					c.host.DismissCompactSidebar()
					c.OpenActionWindow(entry.PluginID, action)
				})
			}
		})
}
