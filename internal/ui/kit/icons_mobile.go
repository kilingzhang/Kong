package kit

import (
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

var (
	MobilePulseIcon = IconRef{
		Symbol: "waveform.path.ecg",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M1.5 8.5h2.7l1.6-4.4 2.4 7.8 2.1-5.4 1.3 2h2.9"/>` +
				`</svg>`,
		)),
	}
	MobileSessionsIcon = IconRef{
		Symbol: "bubble.left.and.bubble.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.5h7.2a1.3 1.3 0 0 1 1.3 1.3v3.9a1.3 1.3 0 0 1-1.3 1.3H5.5l-2.4 2v-2H2.5a1.3 1.3 0 0 1-1.3-1.3V4.8a1.3 1.3 0 0 1 1.3-1.3z"/>` +
				`<path d="M11 6.2h2.2a1.3 1.3 0 0 1 1.3 1.3v3.3a1.3 1.3 0 0 1-1.3 1.3h-.5v1.6l-1.9-1.6H7.8"/>` +
				`</svg>`,
		)),
	}
	MobileUsageIcon = IconRef{
		Symbol: "chart.bar",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.8" y="8.6" width="3" height="5.2" rx="0.8"/>` +
				`<rect x="6.5" y="2.2" width="3" height="11.6" rx="0.8"/>` +
				`<rect x="11.2" y="5.4" width="3" height="8.4" rx="0.8"/>` +
				`</svg>`,
		)),
	}
	// TaskIcon stands for tasks everywhere: the section, a task's tab, and the
	// chip of a chat.
	TaskIcon = IconRef{
		Symbol: "checklist",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="3.9" cy="4.6" r="2.1"/><path d="M3 4.6l.7.7 1.2-1.3"/><circle cx="3.9" cy="11.4" r="2.1"/>` +
				`<path d="M8.6 4.6h5.6M8.6 11.4h5.6"/>` +
				`</svg>`,
		)),
	}
	// MobileBotsIcon has no SF Symbol counterpart, so it draws its own robot
	// head in the dock glyphs' stroke weight.
	MobileBotsIcon = IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.6" y="5" width="10.8" height="8.4" rx="2.4"/>` +
				`<path d="M8 5V2.9"/><circle cx="8" cy="2.3" r=".75" fill="currentColor" stroke="none"/>` +
				`<circle cx="5.9" cy="8.7" r=".95" fill="currentColor" stroke="none"/><circle cx="10.1" cy="8.7" r=".95" fill="currentColor" stroke="none"/>` +
				`<path d="M6.5 11.1h3"/>` +
				`</svg>`,
		)),
	}
	// AppsIcon is four tiles, for the apps bots use.
	AppsIcon = IconRef{
		Symbol: "square.grid.2x2",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round">` +
				`<rect x="2.4" y="2.4" width="4.6" height="4.6" rx="1.3"/><rect x="9" y="2.4" width="4.6" height="4.6" rx="1.3"/>` +
				`<rect x="2.4" y="9" width="4.6" height="4.6" rx="1.3"/><rect x="9" y="9" width="4.6" height="4.6" rx="1.3"/>` +
				`</svg>`,
		)),
	}
	MobileKeyboardIcon = IconRef{
		Symbol: "keyboard",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.6" y="3.6" width="12.8" height="8.8" rx="1.8"/>` +
				`<path d="M4 6.5h1.2M6.8 6.5H8M9.6 6.5h2.4M4 9.5h8"/>` +
				`</svg>`,
		)),
	}
	MobileKeyboardDismissIcon = IconRef{
		Symbol: "keyboard.chevron.compact.down",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.8" y="2.2" width="12.4" height="7.4" rx="1.6"/>` +
				`<path d="M4.2 4.9h1.2M7.2 4.9h1.6M10.6 4.9h1.2M4.8 7.3h6.4M5.4 11.7 8 13.9l2.6-2.2"/>` +
				`</svg>`,
		)),
	}
	MobileAnnotateLineIcon = IconRef{
		Symbol: "plus.bubble",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.6 4.2A1.8 1.8 0 0 1 4.4 2.4h7.2a1.8 1.8 0 0 1 1.8 1.8v5.6a1.8 1.8 0 0 1-1.8 1.8H6.8L3.8 14v-2.4h-.2a1.8 1.8 0 0 1-1-1.8V4.2Z"/>` +
				`<path d="M8 5.1v3.8M6.1 7h3.8"/>` +
				`</svg>`,
		)),
	}
	WindowsDeviceIcon = IconRef{
		Symbol: "pc",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="1.6" y="2.2" width="8.8" height="6.5" rx="1.3"/>` +
				`<path d="M6 11.1h2.2M7.1 8.7v2.4M12.1 5.6h1.4a1.2 1.2 0 0 1 1.2 1.2v5.3a1.2 1.2 0 0 1-1.2 1.2h-3"/>` +
				`</svg>`,
		)),
	}
	LinuxDeviceIcon = IconRef{
		Symbol: "server.rack",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.4" width="12" height="5" rx="1.3"/>` +
				`<rect x="2" y="8.6" width="12" height="5" rx="1.3"/>` +
				`<path d="M4.4 4.9h.01M4.4 11.1h.01M7 4.9h4.6M7 11.1h4.6"/>` +
				`</svg>`,
		)),
	}
	PhoneDeviceIcon = IconRef{
		Symbol: "iphone",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="4.2" y="1.6" width="7.6" height="12.8" rx="1.8"/>` +
				`<path d="M6.9 3.1h2.2M7.3 12.6h1.4"/>` +
				`</svg>`,
		)),
	}
)

// PlatformDeviceIcon returns the device glyph that matches a host platform, so
// device rows read at a glance without repeating the operating system in text.
func PlatformDeviceIcon(platform string) IconRef {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "windows":
		return WindowsDeviceIcon
	case "linux":
		return LinuxDeviceIcon
	case "ios", "ipados":
		return PhoneDeviceIcon
	default:
		return WSDeviceIcon
	}
}
