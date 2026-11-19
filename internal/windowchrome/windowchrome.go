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
}
