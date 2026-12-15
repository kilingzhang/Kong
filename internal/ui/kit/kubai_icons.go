package kit

import (
	"fmt"
	"sync"

	"github.com/egoist/mygo/ui"
	kubairesources "kong/resources/kubai"
	uiresources "kong/resources/ui"
)

// Kubai Icons copyright (c) 2026 Kubai087 and contributors, MIT licensed.
// The source commit, renderer and colors are recorded in resources/kubai/manifest.json.
// MyGo v0.9.0 does not render SVG filters. WebKit-generated transparent bitmaps
// retain the official renderer output, including outer masks, shadows and highlights.

var (
	kubaiBitmapCache sync.Map
	uiImageCache     sync.Map
)

// KubaiIcon returns a shared full-color bitmap. Render it with ui.Image, not
// ui.Icon, which tints a vector mask with the surrounding text color.
func KubaiIcon(name string) *ui.Bitmap {
	aliases := map[string]string{
		"gear": "settings", "general": "settings", "interface": "app-window", "workspace": "app-window", "sessions": "app-window",
		"themes": "palette", "appearance": "palette", "shortcuts": "keyboard",
		"agents": "terminal", "tools": "plug", "integrations": "plug", "notifications": "bell", "remote": "globe",
		"creation": "hammer", "labs": "sliders", "logs": "sidebar", "advanced": "hammer", "system": "hammer",
		"developer": "hammer", "back": "arrow-left", "forward": "arrow-right",
		"computer": "monitor", "devices": "monitor", "new": "circle-plus", "bots": "bot",
		"working": "clock", "scheduled_tasks": "clock", "blocked": "hourglass", "error": "triangle-alert", "done": "circle-check", "close": "circle-x", "configuration": "sliders", "sound": "speaker",
	}
	if canonical, ok := aliases[name]; ok {
		name = canonical
	}
	if value, ok := kubaiBitmapCache.Load(name); ok {
		return value.(*ui.Bitmap)
	}
	data, err := kubairesources.Assets.ReadFile(name + "@3x.png")
	if err != nil {
		panic(fmt.Sprintf("Kubai icon %q is not bundled: %v", name, err))
	}
	bitmap, err := ui.DecodeBitmap(data)
	if err != nil {
		panic(fmt.Sprintf("decode Kubai icon %q: %v", name, err))
	}
	existing, _ := kubaiBitmapCache.LoadOrStore(name, bitmap)
	return existing.(*ui.Bitmap)
}

// UIImage returns a cached light or dark chrome bitmap bundled in resources/ui.
func UIImage(name string, dark bool) *ui.Bitmap {
	appearance := "light"
	if dark {
		appearance = "dark"
	}
	path := "ui/" + name + "-" + appearance + "@2x.png"
	if img, ok := uiImageCache.Load(path); ok {
		return img.(*ui.Bitmap)
	}
	data, err := uiresources.TrafficLights.ReadFile(path)
	if err != nil {
		return nil
	}
	img, err := ui.DecodeBitmap(data)
	if err != nil {
		return nil
	}
	uiImageCache.Store(path, img)
	return img
}
