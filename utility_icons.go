package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// Utility glyphs follow the surrounding control color. Full-color Kubai artwork
// is reserved for settings categories and application identity.
func notificationStatusGlyph(c *ui.Context, p kit.Palette, name string) {
	icon, color := kit.StatusWorkingIcon, p.Info
	switch name {
	case "blocked":
		icon, color = kit.StatusBlockedIcon, p.Warning
	case "error":
		icon, color = kit.StatusErrorIcon, p.Danger
	case "done":
		icon, color = kit.StatusDoneIcon, p.Success
	}
	// The canvas color is the readable foreground on every semantic fill:
	// near-white in light themes, near-black in dark ones.
	ui.Box(c).Size(22, 22).Radius(11).Background(color).Shrink(0).Center().Children(func() {
		icon.StandardView(c, p.Canvas)
	})
}
