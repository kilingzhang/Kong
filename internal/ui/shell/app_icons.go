package shell

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"runtime"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
	"kong/internal/client/hostsys"
	"kong/internal/ui/kit"
	"kong/resources"
)

const (
	AppIconDefaultLight = "default-light"
	AppIconDefaultDark  = "default-dark"

	errCreateTrayIcon = "create-tray-icon"
	errSetTrayIcon    = "set-tray-icon"
	errSetDockIcon    = "set-dock-icon"
)

// AppIconPalette captures the resolved theme colors used to tint the app icon variants.
type AppIconPalette struct {
	Dark                                  bool
	Canvas, Primary, Secondary, Highlight s.Color
}

// AppIconArtwork caches encoded Dock/tray PNG payloads and badge bitmap for one palette.
type AppIconArtwork struct {
	Palette    AppIconPalette
	Dock, Tray []byte
	Badge      *ui.Bitmap
}

// AppIconHooks optionally overrides native Dock/Tray/AppKit side effects during headless tests.
type AppIconHooks struct {
	NativeRuntimeReady func() bool
	DockPolicy         func() mygo.ActivationPolicy
	SetDockVisible     func(show bool)
	ReinstallAppMenu   func()
	SetDockIcon        func(icon []byte) error
	CreateTray         func(icon *AppIconArtwork) (*mygo.Tray, error)
	SetTrayIcon        func(tray *mygo.Tray, icon []byte) error
	DestroyTray        func()
}

// AppIconState owns active artwork, applied native icon snapshots, tray handle, and system dark flag.
type AppIconState struct {
	Tray        *mygo.Tray
	Current     *AppIconArtwork
	AppliedDock *AppIconArtwork
	AppliedTray *AppIconArtwork
	SystemDark  bool
	Hooks       *AppIconHooks
}

// AppIconDockData returns the 1024px PNG bytes for macOS Dock and menu icon APIs.
func AppIconDockData(variant string) []byte {
	path := "appicons/" + variant + "@dock.png"
	if variant == AppIconDefaultLight {
		path = "icon.png"
	}
	data, err := resources.AppIcons.ReadFile(path)
	if err != nil {
		panic(fmt.Sprintf("app icon dock asset %q is not bundled: %v", variant, err))
	}
	return data
}

var (
	lightAppIconBase = sync.OnceValue(func() *image.NRGBA { return appIconBase(AppIconDefaultLight) })
	darkAppIconBase  = sync.OnceValue(func() *image.NRGBA { return appIconBase(AppIconDefaultDark) })
)

func appIconBase(variant string) *image.NRGBA {
	source, err := png.Decode(bytes.NewReader(AppIconDockData(variant)))
	if err != nil {
		panic(fmt.Sprintf("decode app icon %q: %v", variant, err))
	}
	base := image.NewNRGBA(image.Rect(0, 0, 512, 512))
	draw.CatmullRom.Scale(base, base.Bounds(), source, source.Bounds(), draw.Src, nil)
	return base
}

func renderThemedAppIcon(palette AppIconPalette) *AppIconArtwork {
	base := lightAppIconBase
	if palette.Dark {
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
		original := s.RGBA(uint8(red), uint8(green), uint8(blue), 1)
		recolored := original.Mix(palette.Canvas, .20)
		if chroma > 36 {
			accent := palette.Primary
			if blue > red {
				accent = palette.Secondary.Mix(palette.Highlight, float32(max(0, green-red))/float32(chroma))
			} else if blue > green {
				accent = accent.Mix(palette.Secondary, float32(blue-green)/float32(chroma))
			}
			tone := float32(red*3+green*6+blue) / 2550
			accent = accent.Mix(s.RGBA(255, 255, 255, 1), max(0, tone-.5)*.42)
			accent = accent.Mix(s.RGBA(0, 0, 0, 1), max(0, .5-tone)*.42)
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
	return &AppIconArtwork{Palette: palette, Dock: encodeAppIconPNG(icon), Tray: encodeAppIconPNG(tray), Badge: bitmap}
}

func encodeAppIconPNG(icon *image.NRGBA) []byte {
	var pngData bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&pngData, icon); err != nil {
		panic(err)
	}
	return pngData.Bytes()
}

// ActiveAppIconPalette resolves the palette currently driving dynamic Dock/tray icon recoloring.
func (ctl *Controller) ActiveAppIconPalette() AppIconPalette {
	dark := ctl.AppIcon.SystemDark
	switch ctl.host.Prefs().Interface.Scheme {
	case 1:
		dark = false
	case 2:
		dark = true
	}
	palette := ctl.host.ThemePaletteNoPreview(dark, kit.Colors(dark))
	primary, secondary, highlight := kit.PixelAccents(dark, palette)
	return AppIconPalette{Dark: dark, Canvas: palette.Canvas, Primary: primary, Secondary: secondary, Highlight: highlight}
}

// RefreshThemedAppIcon rebuilds cached artwork when the active icon palette changed.
func (ctl *Controller) RefreshThemedAppIcon() bool {
	palette := ctl.ActiveAppIconPalette()
	if ctl.AppIcon.Current != nil && ctl.AppIcon.Current.Palette == palette {
		return false
	}
	ctl.AppIcon.Current = renderThemedAppIcon(palette)
	return true
}

// CurrentAppIcon returns the rendered artwork for the active theme palette, generating it on first read.
func (ctl *Controller) CurrentAppIcon() *AppIconArtwork {
	if ctl.AppIcon.Current == nil {
		ctl.RefreshThemedAppIcon()
	}
	return ctl.AppIcon.Current
}

// CurrentAppIconBadge returns the badge bitmap rendered inside tray panel and onboarding hero headers.
func (ctl *Controller) CurrentAppIconBadge() ui.ImageSource {
	return ctl.CurrentAppIcon().Badge
}

// CurrentAppIconDockData returns the 512px encoded Dock PNG payload matching the current palette.
func (ctl *Controller) CurrentAppIconDockData() []byte {
	return ctl.CurrentAppIcon().Dock
}

// SetupTray initializes Dock and tray icon state during desktop startup.
func (ctl *Controller) SetupTray() { ctl.UpdateAppIcon() }

// DockVisible retains a Dock recovery surface whenever no tray exists.
func (ctl *Controller) DockVisible() bool {
	if ctl.AppIcon.Tray == nil {
		return true
	}
	return ctl.host.Prefs().Interface.IconLocation != "Menu bar only" && !ctl.host.IsBackgrounded()
}

func (ctl *Controller) isNativeRuntimeReady() bool {
	if ctl.AppIcon.Hooks != nil && ctl.AppIcon.Hooks.NativeRuntimeReady != nil {
		return ctl.AppIcon.Hooks.NativeRuntimeReady()
	}
	return mygo.App.IsReady()
}

// UpdateDockVisibility synchronizes macOS ActivationPolicy (Regular vs Accessory) with DockVisible.
func (ctl *Controller) UpdateDockVisibility() {
	if !kit.PlatformDesktop || !ctl.isNativeRuntimeReady() {
		return
	}
	show := ctl.DockVisible()
	want := mygo.ActivationPolicyAccessory
	if show {
		want = mygo.ActivationPolicyRegular
	}
	var current mygo.ActivationPolicy
	if ctl.AppIcon.Hooks != nil && ctl.AppIcon.Hooks.DockPolicy != nil {
		current = ctl.AppIcon.Hooks.DockPolicy()
	} else {
		current = mygo.App.ActivationPolicy()
	}
	if current == want {
		return
	}
	if ctl.AppIcon.Hooks != nil && ctl.AppIcon.Hooks.SetDockVisible != nil {
		ctl.AppIcon.Hooks.SetDockVisible(show)
	} else if show {
		mygo.App.Dock.Show()
	} else {
		mygo.App.Dock.Hide()
	}
	if show && runtime.GOOS == "darwin" {
		if ctl.AppIcon.Hooks != nil && ctl.AppIcon.Hooks.ReinstallAppMenu != nil {
			ctl.AppIcon.Hooks.ReinstallAppMenu()
		} else {
			ctl.host.ReinstallApplicationMenu()
		}
	}
}

// RefreshSystemAppearance separates the host appearance from the in-app Light/Dark override.
func (ctl *Controller) RefreshSystemAppearance() bool {
	dark := hostsys.SystemAppearanceIsDark()
	changed := ctl.AppIcon.SystemDark != dark
	ctl.AppIcon.SystemDark = dark
	return changed
}

// UpdateAppIcon renders themed artwork and synchronizes Dock and native tray icons/visibility.
func (ctl *Controller) UpdateAppIcon() {
	if !kit.PlatformDesktop || !ctl.host.RuntimeReady() {
		return
	}
	appearanceChanged := ctl.RefreshSystemAppearance()
	iconChanged := ctl.RefreshThemedAppIcon()
	icon := ctl.CurrentAppIcon()
	if appearanceChanged || iconChanged {
		ctl.host.InvalidateAllWindows()
	}
	ctl.host.ClearAppIconErrors()
	if !ctl.isNativeRuntimeReady() {
		return
	}
	hooks := ctl.AppIcon.Hooks
	if runtime.GOOS == "darwin" && ctl.AppIcon.AppliedDock != icon {
		var err error
		if hooks != nil && hooks.SetDockIcon != nil {
			err = hooks.SetDockIcon(icon.Dock)
		} else {
			err = mygo.App.Dock.SetIcon(icon.Dock)
		}
		if err != nil {
			ctl.host.SetAppIconError(errSetDockIcon, err)
		} else {
			ctl.AppIcon.AppliedDock = icon
		}
	}
	location := ctl.host.Prefs().Interface.IconLocation
	if location != "Dock only" {
		if ctl.AppIcon.Tray == nil {
			var (
				tray *mygo.Tray
				err  error
			)
			if hooks != nil && hooks.CreateTray != nil {
				tray, err = hooks.CreateTray(icon)
			} else {
				m := ctl.host.Tx()
				tray, err = mygo.NewTray(mygo.TrayOptions{ID: "kong", Icon: icon.Tray, ToolTip: m.AppName(), Menu: ctl.TrayMenu()})
				if err == nil {
					ctl.AppIcon.Tray = tray
					ctl.InstallTrayPanel(tray)
				}
			}
			if err != nil {
				ctl.host.SetAppIconError(errCreateTrayIcon, err)
				ctl.UpdateDockVisibility()
				return
			}
			ctl.AppIcon.Tray = tray
			ctl.AppIcon.AppliedTray = icon
		} else if ctl.AppIcon.AppliedTray != icon {
			var err error
			if hooks != nil && hooks.SetTrayIcon != nil {
				err = hooks.SetTrayIcon(ctl.AppIcon.Tray, icon.Tray)
			} else {
				err = ctl.AppIcon.Tray.SetIcon(icon.Tray, false)
			}
			if err != nil {
				ctl.host.SetAppIconError(errSetTrayIcon, err)
			} else {
				ctl.AppIcon.AppliedTray = icon
			}
			ctl.SyncTrayMenu()
		}
	} else if ctl.AppIcon.Tray != nil {
		if hooks != nil && hooks.DestroyTray != nil {
			hooks.DestroyTray()
		} else {
			ctl.CloseTrayPanel()
			ctl.AppIcon.Tray.Destroy()
			ctl.AppIcon.Tray = nil
			ctl.AppIcon.AppliedTray = nil
		}
	}
	ctl.UpdateDockVisibility()
}

// DestroyTray tears down an active tray handle and closes any attached tray panel on exit.
func (ctl *Controller) DestroyTray() {
	if ctl.AppIcon.Tray == nil {
		return
	}
	ctl.CloseTrayPanel()
	ctl.AppIcon.Tray.Destroy()
	ctl.AppIcon.Tray = nil
	ctl.AppIcon.AppliedTray = nil
}
