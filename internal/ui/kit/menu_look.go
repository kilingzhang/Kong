package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MenuLook is the look of a menu that opens under its button: Kong's rows are
// roomier than the engine's own. panel is what the menu's panel wears over the
// theme's look.
func MenuLook(panel ...s.Attr) ui.PopoverMenuButtonOptions {
	return ui.PopoverMenuButtonOptions{
		Panel:     s.Of(s.MinWidth(180), s.Of(panel...)),
		Item:      s.Of(s.Padding(6, 8), s.MinHeight(28), s.Radius(Theme().Radius)),
		Separator: s.Margin(4, 8),
	}
}

// SettingsMenuLook is MenuLook on the pages of Settings and Usage, whose popups
// stand on a ground and in a shadow of their own.
func SettingsMenuLook(p Palette) ui.PopoverMenuButtonOptions {
	_, _, _, _, _, _, _, ground := SettingsSurfacesFor(Theme())
	return MenuLook(s.Background(ground), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Radius(10),
		s.Shadow(s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, 0.28)}))
}
