package kit

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func deviceAppIcon(symbol, paths string) IconRef {
	return IconRef{Symbol: symbol, Weight: sfsymbols.Medium, SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` + paths + `</svg>`,
	))}
}

// deviceAppIcons are the glyphs of the device's own apps that bots can use.
var deviceAppIcons = map[string]IconRef{
	"calendar":  deviceAppIcon("calendar", `<rect x="2.2" y="3" width="11.6" height="10.8" rx="2"/><path d="M2.4 6.6h11.2M5.3 1.8v2.4M10.7 1.8v2.4"/>`),
	"contacts":  deviceAppIcon("person.crop.circle", `<circle cx="8" cy="8" r="6.2"/><circle cx="8" cy="6.5" r="2"/><path d="M4.3 12.6c.6-1.7 2-2.6 3.7-2.6s3.1.9 3.7 2.6"/>`),
	"reminders": deviceAppIcon("checklist", `<path d="M2 4.2l1.2 1.2 2-2.3M2 11l1.2 1.2 2-2.3M8 4.6h6M8 11.4h6"/>`),
	"health":    deviceAppIcon("heart", `<path d="M8 13.4C3.900 10.600 2 8.500 2 6.100a3.100 3.100 0 0 1 6-1.100 3.100 3.100 0 0 1 6 1.100c0 2.400-1.900 4.500-6 7.300z"/>`),
	"location":  deviceAppIcon("location", `<path d="M13.8 2.2 2.4 6.9l4.9 1.8 1.8 4.9z"/>`),
	"alarms":    deviceAppIcon("alarm", `<circle cx="8" cy="8.6" r="5"/><path d="M8 5.8v2.8l1.8 1.2M2 4.2l2.2-2M14 4.2l-2.2-2"/>`),
	"home":      deviceAppIcon("house", `<path d="M2.2 7.4 8 2.4l5.8 5M3.8 6.2v7.2h8.4V6.2M6.6 13.2V9.6h2.8v3.6"/>`),
}

// RenderDeviceAppTile draws one of the device's own apps on the tile of an app.
func RenderDeviceAppTile(app string, size float32) {
	appTile(size, func() { deviceAppIcons[app].DrawView(size*.54, s.Palette.Text.Alpha(.8), 0, true) })
}
