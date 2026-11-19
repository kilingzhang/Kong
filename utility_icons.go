package main

import "github.com/egoist/mygo/ui"

// Utility glyphs follow the surrounding control color. Full-color Kubai artwork
// is reserved for settings categories and application identity.
func notificationStatusGlyph(c *ui.Context, p uiPalette, name string) {
	icon, color := statusWorkingIcon, p.Info
	switch name {
	case "blocked":
		icon, color = statusBlockedIcon, p.Warning
	case "error":
		icon, color = statusErrorIcon, p.Danger
	case "done":
		icon, color = statusDoneIcon, p.Success
	}
	// The canvas color is the readable foreground on every semantic fill:
	// near-white in light themes, near-black in dark ones.
	ui.Box(c).Size(22, 22).Radius(11).Background(color).Shrink(0).Center().Children(func() {
		icon.standardView(c, p.Canvas)
	})
}
