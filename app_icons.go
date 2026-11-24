package main

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/png"
	"sync"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
)

const (
	appIconDefaultLight = "default-light"
	appIconDefaultDark  = "default-dark"
)

// Only the two icon-style renditions ship. Retired brand variants may remain on
// disk for history, but they are not part of the signed bundle.
//
//go:embed resources/icon.png resources/appicons/default-light@*.png resources/appicons/default-dark@*.png
var appIconAssets embed.FS

var appIconBitmapCache sync.Map

type appIconPalette struct {
	dark                                  bool
	canvas, primary, secondary, highlight ui.Color
}

type appIconArtwork struct {
	palette    appIconPalette
	dock, tray []byte
	badge      *ui.Bitmap
}

// appIconDockData returns the 1024px PNG bytes for macOS Dock and menu icon APIs.
func appIconDockData(variant string) []byte {
	path := "resources/appicons/" + variant + "@dock.png"
	if variant == appIconDefaultLight {
		path = "resources/icon.png"
	}
	data, err := appIconAssets.ReadFile(path)
	if err != nil {
		panic(fmt.Sprintf("app icon dock asset %q is not bundled: %v", variant, err))
	}
	return data
}

func appIconBitmap(path string) *ui.Bitmap {
	if cached, ok := appIconBitmapCache.Load(path); ok {
		return cached.(*ui.Bitmap)
	}
	data, err := appIconAssets.ReadFile(path)
	if err != nil {
		panic(fmt.Sprintf("app icon bitmap %q is not bundled: %v", path, err))
	}
	bitmap, err := ui.DecodeBitmap(data)
	if err != nil {
		panic(fmt.Sprintf("decode app icon bitmap %q: %v", path, err))
	}
	existing, _ := appIconBitmapCache.LoadOrStore(path, bitmap)
	return existing.(*ui.Bitmap)
}

// appIconBadge returns the crisp 128px full-bleed squircle bitmap for tray headers.
func appIconBadge(variant string) *ui.Bitmap {
	return appIconBitmap("resources/appicons/" + variant + "@badge.png")
}

func (a *app) activeAppIconPalette() appIconPalette {
	dark := a.systemDark
	switch a.prefs.Interface.Scheme {
	case 1:
		dark = false
	case 2:
		dark = true
	}
	palette := a.themePaletteWithPreview(dark, uiColors(dark), false)
	primary, secondary, highlight := pixelAccents(dark, palette)
	return appIconPalette{dark: dark, canvas: palette.Canvas, primary: primary, secondary: secondary, highlight: highlight}
}

func (a *app) refreshThemedAppIcon() bool {
	palette := a.activeAppIconPalette()
	if a.appIcon != nil && a.appIcon.palette == palette {
		return false
	}
	a.appIcon = renderThemedAppIcon(palette)
	return true
}

func (a *app) currentAppIcon() *appIconArtwork {
	if a.appIcon == nil {
		a.refreshThemedAppIcon()
	}
	return a.appIcon
}

var remoteAppIconBadgeCache sync.Map // map[appIconPalette]*ui.Bitmap

func (a *app) currentAppIconBadge() *ui.Bitmap {
	if a.settings.editingRemotePrefsID != "" {
		palette := a.activeAppIconPalette()
		if cached, ok := remoteAppIconBadgeCache.Load(palette); ok {
			return cached.(*ui.Bitmap)
		}
		badge := renderThemedAppIcon(palette).badge
		remoteAppIconBadgeCache.Store(palette, badge)
		return badge
	}
	return a.currentAppIcon().badge
}

func (a *app) currentAppIconDockData() []byte {
	return a.currentAppIcon().dock
}

var (
	lightAppIconBase = sync.OnceValue(func() *image.NRGBA { return appIconBase(appIconDefaultLight) })
	darkAppIconBase  = sync.OnceValue(func() *image.NRGBA { return appIconBase(appIconDefaultDark) })
)

func appIconBase(variant string) *image.NRGBA {
	source, err := png.Decode(bytes.NewReader(appIconDockData(variant)))
	if err != nil {
		panic(fmt.Sprintf("decode app icon %q: %v", variant, err))
	}
	base := image.NewNRGBA(image.Rect(0, 0, 512, 512))
	draw.CatmullRom.Scale(base, base.Bounds(), source, source.Bounds(), draw.Src, nil)
	return base
}

func renderThemedAppIcon(palette appIconPalette) *appIconArtwork {
	base := lightAppIconBase
	if palette.dark {
		base = darkAppIconBase
	}
	source := base()
	icon := image.NewNRGBA(source.Bounds())
	for offset := 0; offset < len(source.Pix); offset += 4 {
		if source.Pix[offset+3] == 0 {
			continue
		}
		red, green, blue := int(source.Pix[offset]), int(source.Pix[offset+1]), int(source.Pix[offset+2])
		chroma := max(red, green, blue) - min(red, green, blue)
		original := ui.RGBA(uint8(red), uint8(green), uint8(blue), 1)
		recolored := original.Mix(palette.canvas, .20)
		if chroma > 36 {
			accent := palette.primary
			if blue > red {
				accent = palette.secondary.Mix(palette.highlight, float32(max(0, green-red))/float32(chroma))
			} else if blue > green {
				accent = accent.Mix(palette.secondary, float32(blue-green)/float32(chroma))
			}
			tone := float32(red*3+green*6+blue) / 2550
			accent = accent.Mix(ui.RGBA(255, 255, 255, 1), max(0, tone-.5)*.42)
			accent = accent.Mix(ui.RGBA(0, 0, 0, 1), max(0, .5-tone)*.42)
			recolored = recolored.Mix(accent, min(.9, float32(chroma-36)/56))
		}
		icon.Pix[offset], icon.Pix[offset+1], icon.Pix[offset+2] = recolored.R, recolored.G, recolored.B
		icon.Pix[offset+3] = source.Pix[offset+3]
	}
	plate := icon.SubImage(image.Rect(50, 50, 462, 462))
	badge := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	draw.CatmullRom.Scale(badge, badge.Bounds(), plate, plate.Bounds(), draw.Src, nil)
	tray := image.NewNRGBA(image.Rect(0, 0, 36, 36))
	draw.CatmullRom.Scale(tray, tray.Bounds().Inset(2), plate, plate.Bounds(), draw.Src, nil)
	badgePNG := encodeAppIconPNG(badge)
	bitmap, err := ui.DecodeBitmap(badgePNG)
	if err != nil {
		panic(err)
	}
	return &appIconArtwork{palette: palette, dock: encodeAppIconPNG(icon), tray: encodeAppIconPNG(tray), badge: bitmap}
}

func encodeAppIconPNG(icon *image.NRGBA) []byte {
	var pngData bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&pngData, icon); err != nil {
		panic(err)
	}
	return pngData.Bytes()
}
