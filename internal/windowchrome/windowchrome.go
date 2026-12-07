// Package windowchrome configures native macOS fullscreen window chrome.
package windowchrome

import "github.com/egoist/mygo"

// Service configures the main window without replacing its native controls.
//
//mygo:native
type Service interface {
	// Configure preserves transparent chrome when the system reveals fullscreen controls.
	//mygo:mainthread
	Configure(win *mygo.Window, onExitFullScreen func()) error

	// SetControlsHidden hides or shows the window's own title bar buttons, for a
	// window whose content takes the whole of a small frame.
	//mygo:mainthread
	SetControlsHidden(win *mygo.Window, hidden bool) error

	// SetMetalHUD shows or hides the system Metal performance HUD on the
	// window's CAMetalLayers, now and on the layers MyGo creates later.
	// elements is the MTL_HUD_ELEMENTS value; it is empty when disabled.
	// scale is MTL_HUD_SCALE as a fraction of the layer width.
	// topInset is the bottom edge of the window's toolbar in points, which the
	// compact layout clears before drawing its readout.
	//mygo:mainthread
	SetMetalHUD(win *mygo.Window, enabled bool, elements string, scale float64, topInset float64) error
}
